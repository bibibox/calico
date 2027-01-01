package web

import (
	"strings"
	"testing"
)

// 07k-project-outputs.js with the real 07d/07e/07h/07j page in node over a string-backed DOM: one GET per page entry
// (again on a directory change, a session move, refresh or retry), only well-formed rows, escaped; the overview's latest
// three and the resources page's all; files opening on their own computer only, addresses in a new tab, the source
// session by navigation; computer / offline / same-name paths said; pins landing in 常用 under the links; removal only
// after confirming, then an undo offer; undo and the removed list restoring alike (a failure offering retry), removed rows
// kept off the overview and 常用; the add dialog's checks and drafts; one write at a time; another project, leaving or
// sign-out dropping answers in flight, the dialog, the removed view and undo offers.
func TestProjectOutputsBehavior(t *testing.T) {
	t.Parallel()
	var src strings.Builder
	src.WriteString("const __S = { get view() { return view; } };\n")
	for _, name := range []string{"js/07d-projects.js", "js/07e-project-sessions.js", "js/07h-project-shared.js", "js/07h-project-activity.js", "js/07j-project-links.js", "js/07k-project-outputs.js"} {
		b, err := rawFS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		src.Write(b)
		src.WriteString("\n")
	}
	script := "(async () => {\n" + projOutputsStubs + projResourceMenuStubs + src.String() + projOutputsChecks +
		"\n})().then(() => process.stdout.write(\"ok\"), (e) => { process.stdout.write(\"FAIL \" + (e && e.stack || e)); process.exitCode = 1; });\n"
	out, err := runNodeScriptOutput(t, "", script)
	if err != nil || !strings.HasSuffix(strings.TrimSpace(string(out)), "ok") {
		t.Fatalf("project outputs checks failed: %v\n%s", err, out)
	}
}

const projOutputsStubs = `
const assert = (c, m) => { if (!c) throw new Error("FAIL: " + m); };
const inlineDirPick = () => null;
const esc = (v) => String(v ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const tx = (k, zh, vars) => String(zh).replace(/\{(\w+)\}/g, (m, n) => (vars && vars[n] != null ? String(vars[n]) : m));
const tick = () => new Promise((r) => setImmediate(r));
let view = "projects", focused = null, okConfirm = true, asked = "", asking = () => {};
const location = { hash: "#/projects/p1" };
const document = { get activeElement() { return focused; }, body: {} };
const state = { ok: true, machines: [{ local: true, id: "", name: "mbp" }, { id: "studio", name: "Studio", online: true }] };
const KIND_LABEL = { claude: "Claude Code" };
const engineGlyph = (k) => "<g>" + k + "</g>";
const calls = [], toasts = [], offers = [], files = [], entered = [], win = {};
const api = (path, opts) => new Promise((res, rej) => calls.push({ path, opts, res, rej }));
const toast = (m, k = "", o = null) => { toasts.push(m); if (o) offers.push({ m, k, o, gone: false }); };
const dismissToastsWhere = (f) => { for (const t of offers) if (f({ dataset: { toastTag: t.o.tag } })) t.gone = true; };
const askUser = async (q) => { asked = q.title + q.text.join(""); asking(); return okConfirm; };
const openFile = (path, opts) => files.push([path, opts]);
const projEnterSession = (s) => entered.push(s);
const projCloseSessionMenus = () => {};
const addEventListener = (t, f) => { win[t] = f; };
const picked = [];
const syncPick = (s) => picked.push(s.hidden);
// The versions dialog: /api/file reads held until answered, blob URLs counted, new chats recorded.
const fetches = [], launched = [], revoked = [];
const authFetch = (url, init) => new Promise((res, rej) => fetches.push({ url, init, res, rej }));
const reply = (body, h = {}, status = 200) => ({ ok: status < 300, status, headers: { get: (k) => h[k] ?? null }, text: async () => body, blob: async () => new Blob([body]), json: async () => JSON.parse(body) });
const projLaunchOpen = (...a) => launched.push(a);
const kb = (n) => (n / 1024).toFixed(1) + " KB";
let blobs = 0;
URL.createObjectURL = () => "blob:u" + ++blobs;
URL.revokeObjectURL = (u) => revoked.push(u);
function find(html, s) {
  const m = /^\[([\w-]+)(?:="([^"]*)")?\]$/.exec(s);
  return m && html.includes(m[2] === undefined ? " " + m[1] : m[1] + '="' + m[2] + '"') ? { focus() {} } : null;
}
// A <section> of host.html whose opening tag starts with open, read and written as innerHTML.
function part(host, open) {
  if (!host.html.includes(open)) return null;
  const at = () => { const i = host.html.indexOf(">", host.html.indexOf(open)) + 1; return [i, host.html.indexOf("</section>", i)]; };
  return { isConnected: true, contains: () => false, querySelector: (s) => find(host.html, s), querySelectorAll: () => [],
    get innerHTML() { const [i, j] = at(); return host.html.slice(i, j); },
    set innerHTML(v) { const [i, j] = at(); host.html = host.html.slice(0, i) + v + host.html.slice(j); } };
}
// 01's patchKeyedList over the string DOM (07h's live sections): the rows written whole, a shell holding its own (kids).
const patchKeyedList = (box, items) => {
  const flat = (its) => its.map((it) => (it.kids ? it.html.replace(/<\/\w+>$/, (end) => flat(it.kids) + end) : it.html)).join("");
  box.innerHTML = flat(items);
};
const body = { html: "", on: {}, scrollTop: 0, textContent: "", contains: () => false, querySelectorAll: () => [],
  get innerHTML() { return this.html; }, set innerHTML(v) { this.html = v; },
  addEventListener(t, f) { (this.on[t] = this.on[t] || []).push(f); },
  querySelector(s) { const m = /^\.(pa-follow|pa-activity|plk|proj-outputs)$/.exec(s); return m ? part(this, '<section class="' + m[1]) : find(this.html, s); } };
const field = () => ({ value: "", readOnly: false, disabled: false, hidden: false, attrs: {}, html: "",
  get innerHTML() { return this.html; }, set innerHTML(v) { this.html = v; }, get options() { return { length: (this.html.match(/<option/g) || []).length }; },
  focus() { focused = this; }, setAttribute(k, v) { this.attrs[k] = v; }, removeAttribute(k) { delete this.attrs[k]; }, addEventListener(t, f) { this["on" + t] = f; } });
const els = { "#po-loc": field(), "#po-name": field(), "#po-machine": field(), "#po-save": field(), "#po-close": field(), "#po-cancel": field(), "#po-error": { textContent: "" },
  "#po-form": { ...field(), reset() { els["#po-loc"].value = els["#po-name"].value = ""; } } };
const dlg = { open: false, on: {}, addEventListener(t, f) { this.on[t] = f; }, showModal() { this.open = true; }, close() { if (!this.open) return; this.open = false; this.on.close(); } };
const pdlg = { ...dlg, on: {}, contains: () => false, querySelector: () => null, querySelectorAll: () => [] };
for (const id of ["head", "cands", "vers", "info", "foot", "q"]) els["#pov-" + id] = field();
els["#pov-pick"] = { hidden: true };
els["#pov-err"] = { textContent: "", get innerHTML() { return this.textContent; }, set innerHTML(v) { this.textContent = v; } };
// Each iframe written into the box is a new one; frame is the last.
let frame = null;
els["#pov-box"] = Object.assign(field(), { querySelector: (s) => (s === "iframe" ? (frame = { srcdoc: "" }) : null) });
const $ = (s) => (s === "#projects-body" ? body : s === "#po-modal" ? dlg : s === "#pov-modal" ? pdlg : els[s] || null);
const target = (attr, v) => { const t = { dataset: { [attr.slice(5).replace(/-(\w)/g, (m, c) => c.toUpperCase())]: v }, closest: (s) => (s.includes("[" + attr + "]") ? t : null) }; return t; };
const click = (attr, v = "") => { for (const f of body.on.click) f({ target: target(attr, v) }); };
const pclick = (attr, v = "") => pdlg.on.click({ target: target(attr, v) });
`

const projOutputsChecks = `
const iso = (sec) => new Date(Date.now() - sec * 1000).toISOString();
const A = (id, o) => ({ id, title: "", at: iso(1), ...o });
const rows = [
  A("a1", { title: "Report <b>", path: "/r/app/out/report.html", source: { kind: "codex", session: "019a-full-session-id", title: "Draft <x>" } }),
  A("a2", { path: "/Users/me/Desktop/report.html", machine: "studio", at: iso(2), source: { kind: "claude", session: "s2", machine: "studio" } }),
  A("a3", { title: "Preview", url: "https://example.com/p?a=1&b=<2>", at: iso(3), pinned: true }),
  A("a4", { path: "/tmp/old/report.html", machine: "gone-mac", at: iso(4), pinned: true }),
  A("a5", { title: "Chart", path: "~/c.png", at: new Date(2020, 0, 2, 12).toISOString() }),
  { id: "", path: "/x1" }, { id: "b1", path: "/x2", url: "https://x2.example.com" }, { id: "b2", url: "javascript:alert(1)" }, { id: "b3" }, A("a1", { path: "/dup" }), null,
];
const P = (dirs) => ({ id: "p1", name: "Alpha", directories: dirs });
projUI.list = [P([{ machine: "", path: "/r/app" }]), { id: "p2", name: "Beta", directories: [] }];
projUI.sessions = [{ kind: "claude", session: "s1", project: "p1", title: "One", status: "done", updated: iso(5) }];
projUI.at = "p1";
const arts = () => calls.filter((c) => c.path.endsWith("/artifacts")), gets = () => arts().filter((c) => !c.opts.body), posts = () => arts().filter((c) => c.opts.body);
const sec = (cls) => body.querySelector("." + cls)?.innerHTML || "";
const name = $("#po-name"), loc = $("#po-loc"), sel = $("#po-machine"), err = $("#po-error"), submit = () => $("#po-form").onsubmit({ preventDefault() {} });

// Overview: one GET to this hub per entry, not per paint; loading first.
renderProjects();
renderProjects();
assert(gets().length === 1 && gets()[0].path === "/api/super/projects/p1/artifacts" && gets()[0].opts.local === true && sec("proj-outputs").includes('<h2>最近产物</h2>') && sec("proj-outputs").includes('role="status">正在加载…'), "one GET per entry");
calls.find((c) => c.path.endsWith("/links")).res({ links: [] });
gets()[0].res({ artifacts: rows });
await tick();
let h = sec("proj-outputs");
assert((h.match(/class="po-row"/g) || []).length === 3 && h.indexOf('data-po-view="a1"') < h.indexOf('data-po-view="a2"') && h.indexOf('data-po-view="a2"') < h.indexOf('data-po-view="a3"') && !h.includes("Chart") && !h.includes("data-po-menu"), "the latest three, newest first, nothing removable");
assert(h.includes('data-pa-tab="resources">全部资料'), "the way to all resources");
assert(h.includes('<span class="plk-ico is-web"><svg') && h.includes('<span class="po-ext">HTML</span>')
  && h.includes('<div class="po-head"><button type="button" class="po-t" data-po-view="a1" aria-haspopup="dialog" title="Report &lt;b&gt;\nHub · /r/app/out/report.html">Report &lt;b&gt;</button></div>'), "a file: kind, extension, escaped title, where it is");
assert(h.includes('<span class="po-where">Hub</span><span class="po-sep" aria-hidden="true">·</span><button type="button" class="po-src" data-po-src="a1" title="回到原会话">Draft &lt;x&gt;</button>') && h.includes(">今天 "), "the source session and the time");
assert(h.includes('<span class="po-where">Studio</span><span class="po-sep" aria-hidden="true">·</span><span class="mono" title="/Users/me/Desktop/report.html">/Users/me/Desktop/report.html</span>') && h.includes('data-po-src="a2" title="回到原会话">新会话</button>'), "another computer; a shared name shows its path");
assert(h.includes('<button type="button" class="po-t" data-po-view="a3" aria-haspopup="dialog" title="Preview\nhttps://example.com/p?a=1&amp;b=&lt;2&gt;">Preview</button></div>') && !h.includes("po-vers") && h.includes('<span class="po-where" title="https://example.com/p?a=1&amp;b=&lt;2&gt;">https://example.com/p?a=1&amp;b=&lt;2&gt;</span><time')
  && h.includes('class="icon-btn po-pin is-on" data-po-pin="a3" aria-pressed="true" title="取消固定" aria-label="固定到常用 · Preview"'), "an address added by hand, pinned");
assert(!body.html.includes("x1") && !body.html.includes("x2.example") && !body.html.includes("javascript") && !body.html.includes("/dup"), "only well-formed rows, once each");
h = sec("plk");
assert(h.includes('<ul class="plk-list po-pins"><li><a class="plk-link" href="https://example.com/p?a=1&amp;b=&lt;2&gt;"') && h.includes('<li><button type="button" class="plk-link" data-po-open="a4" title="report.html\ngone-mac · 离线 · /tmp/old/report.html">')
  && !h.includes("还没有常用链接") && !h.includes("data-po-pin"), "pinned rows under the links, no empty note; an unknown computer is offline");

// Opening: a file on its own computer only; an address by its link; the source session by navigation only.
click("data-po-open", "a1");
click("data-po-open", "a4");
click("data-po-open", "a3");
assert(JSON.stringify(files) === '[["/r/app/out/report.html",{"onlyMachine":""}],["/tmp/old/report.html",{"onlyMachine":"gone-mac"}]]', "files open on their own computer");
click("data-po-src", "a1");
click("data-po-src", "a3");
assert(entered.length === 1 && JSON.stringify(entered[0]) === '{"kind":"codex","session":"019a-full-session-id","machine":"","title":"Draft <x>"}' && !calls.some((c) => c.path.includes("send")), "back to the full source session; nothing sent");

// Pinning: one write at a time; a failure says so; the answer replaces the list and 常用.
click("data-po-pin", "a1");
click("data-po-pin", "a2");
assert(posts().length === 1 && JSON.stringify(posts()[0].opts.body) === '{"id":"a1","pinned":true}' && posts()[0].opts.local === true, "one pin at a time");
posts()[0].rej(new Error("nope <b>"));
await tick();
assert(toasts.at(-1) === "常用没有更新：nope <b>" && !sec("plk").includes('data-po-open="a1"'), "a failed pin says so");
click("data-po-pin", "a1");
posts()[1].res({ artifacts: rows.map((x) => (x?.id === "a1" ? { ...x, pinned: true } : x)) });
await tick();
assert(sec("plk").includes('data-po-open="a1"') && sec("proj-outputs").includes('po-pin is-on" data-po-pin="a1" aria-pressed="true"') && gets().length === 1, "pinned into 常用 without asking again");

// Resources: all rows, removable, with refresh and add; 常用's pinned rows can be unpinned there.
click("data-pa-tab", "resources");
h = sec("proj-outputs");
assert(h.startsWith('<div class="sh"><h2>全部产物</h2><span class="po-acts"><button type="button" class="pa-shlink" data-po-removed>已移除</button><button type="button" class="btn small" data-po-refresh>刷新</button><button type="button" class="btn small" data-po-add aria-haspopup="dialog">添加产物</button></span></div>')
  && (h.match(/class="po-row"/g) || []).length === 5 && h.includes('data-po-menu="a5" popovertarget="proj-resource-menu" aria-haspopup="menu" title="更多操作" aria-label="更多操作 · Chart"') && h.includes('<span class="plk-ico is-pic"><svg') && h.includes(">PNG<") && h.includes(">2020/1/2</time>"), "resources: all rows");
assert(sec("plk").includes('<span class="plk-acts"><button type="button" class="icon-btn po-pin is-on" data-po-pin="a3"'), "unpin in the editable 常用");
resourceChoice("po", "a1", "回到原会话");
assert(entered.length === 2 && entered[1].session === "019a-full-session-id", "the menu opens this output's source");
okConfirm = false;
resourceChoice("po", "a5", "移除记录");
await tick();
assert(posts().length === 2 && asked === "从项目资料中移除「Chart」？只移除这条记录，不会删除原文件。", "declined removal asks nothing");
okConfirm = true;
asking = () => { po.gen++; }; // another project's list by then
resourceChoice("po", "a5", "移除记录");
await tick();
assert(posts().length === 2, "not removed from another project");
asking = () => {};
resourceChoice("po", "a5", "移除记录");
await tick();
assert(JSON.stringify(posts()[2].opts.body) === '{"id":"a5","remove":true}', "removal sends the id only");
posts()[2].res({ artifacts: rows.slice(0, 4), removed: [rows[4], { id: "a1" }] });
await tick();
assert(!sec("proj-outputs").includes("Chart") && sec("proj-outputs").includes('data-po-removed>已移除 <span class="po-n">1</span></button>'), "removed, and counted");
let t = offers.at(-1);
assert(t.m === "已移除「Chart」" && t.k === "" && t.o.ttl === 7000 && t.o.tag === "po" && t.o.action.label === "撤销", "an undo offer naming it");
// Undo: a restore by id; a failure says so and offers another try; the answer brings it back.
t.o.action.run();
assert(posts().length === 4 && JSON.stringify(posts()[3].opts.body) === '{"id":"a5","restore":true}', "undo restores by id");
posts()[3].rej(new Error("nope"));
await tick();
t = offers.at(-1);
assert(t.m === "没有恢复「Chart」：nope" && t.k === "attn" && t.o.tag === "po" && t.o.action.label === "重试" && sec("proj-outputs").includes('<span class="po-n">1</span>'), "a failed undo offers retry");
t.o.action.run();
assert(JSON.stringify(posts()[4].opts.body) === '{"id":"a5","restore":true}', "retry restores the same");
posts()[4].res({ artifacts: rows.slice(0, 5), removed: [] });
await tick();
assert(sec("proj-outputs").includes('data-po-menu="a5"') && sec("proj-outputs").includes("data-po-removed>已移除</button>"), "undone");

// Refresh: asks again; a failure keeps what was read and offers retry.
click("data-po-refresh");
assert(gets().length === 2 && sec("proj-outputs").includes('data-po-refresh aria-busy="true">刷新中…'), "refresh asks again");
gets()[1].rej(new Error("down"));
await tick();
h = sec("proj-outputs");
assert(h.includes('role="alert">刷新失败，显示的是上次的结果：down <button type="button" class="btn small" data-po-retry>重试</button>') && h.includes('data-po-view="a1"'), "a failed refresh keeps the rows");
click("data-po-retry");
assert(gets().length === 3 && !sec("proj-outputs").includes("刷新失败"), "retry");
gets()[2].res({ artifacts: [rows[0], rows[2], rows[4]], removed: [rows[1], rows[3]] });
await tick();

// 已移除: the same place switches to the removed rows, back and refresh; each row only restores (it still opens and
// leads to its session); 常用 and the overview never show them.
assert(sec("proj-outputs").includes('<span class="po-n">2</span>') && !sec("plk").includes('data-po-open="a4"'), "常用 shows no removed row");
click("data-po-removed");
h = sec("proj-outputs");
assert(h.startsWith('<div class="sh"><h2>已移除的产物</h2><span class="po-acts"><button type="button" class="pa-shlink" data-po-back>返回全部产物</button><button type="button" class="btn small" data-po-refresh>刷新</button></span></div>')
  && (h.match(/class="po-row"/g) || []).length === 2 && h.includes('<span class="po-where">gone-mac · 离线</span>') && h.includes('data-po-src="a2" title="回到原会话">新会话</button>') && h.includes(">今天 ")
  && h.includes('<button type="button" class="btn small" data-po-restore="a4" aria-label="恢复 · report.html">恢复</button>') && !h.includes("data-po-pin") && !h.includes("data-po-menu") && !h.includes("data-po-add"), "the removed rows, restorable only");
click("data-po-src", "a2");
assert(entered.at(-1).session === "s2", "a removed row leads back to its session");
click("data-po-restore", "a4");
assert(posts().length === 6 && JSON.stringify(posts()[5].opts.body) === '{"id":"a4","restore":true}', "restore from the list");
posts()[5].res({ artifacts: rows.slice(0, 5), removed: [rows[1]] });
await tick();
h = sec("proj-outputs");
assert(h.includes("<h2>已移除的产物</h2>") && !h.includes('data-po-restore="a4"') && h.includes('data-po-restore="a2"') && sec("plk").includes('data-po-open="a4"'), "restored: off the list, back in 常用");
click("data-pa-tab", "overview");
assert(sec("proj-outputs").includes("<h2>最近产物</h2>") && !sec("proj-outputs").includes("data-po-restore"), "the overview never shows removed rows");
click("data-pa-tab", "resources");
assert(sec("proj-outputs").includes("<h2>全部产物</h2>"), "back on resources: all outputs");
click("data-po-removed");
click("data-po-restore", "a2");
posts()[6].res({ artifacts: rows.slice(0, 5), removed: [] });
await tick();
assert(sec("proj-outputs").includes('data-po-back>返回全部产物</button>') && sec("proj-outputs").includes('<p class="pa-hint">没有已移除的产物'), "nothing removed: said, with the way back");
click("data-po-back");
assert(sec("proj-outputs").includes("<h2>全部产物</h2>") && sec("proj-outputs").includes('data-po-menu="a2"'), "back to all outputs");

// Add by hand: checked before asking; a file goes with its computer, an address alone; failures keep the draft.
click("data-po-add");
assert(dlg.open && focused === loc && sel.options.length === 2 && sel.html.includes('<option value="studio">Studio · 在线</option>') && !sel.hidden, "the dialog, with this hub's computers");
for (const [bad, msg] of [["", "请填写文件路径或网址"], ["out/a.html", "文件请填写绝对路径或 ~/ 开头的路径"], ["C:\\out\\a.html", "文件请填写绝对路径或 ~/ 开头的路径"],["ftp://x.example.com", "请填写 http://"], ["https://u:p@x.example.com", "请填写 http://"]]) {
  loc.value = bad;
  submit();
  assert(err.textContent.startsWith(msg) && loc.attrs["aria-invalid"] === "true" && focused === loc, "refused: " + bad);
}
loc.value = " ~/out/a.html ";
name.value = "x".repeat(101);
submit();
assert(err.textContent === "名称最多 100 个字" && focused === name && !posts().slice(7).length, "a long title");
name.value = "";
sel.value = "studio";
submit();
submit();
assert(posts().length === 8 && JSON.stringify(posts()[7].opts.body) === '{"title":"","path":"~/out/a.html","machine":"studio"}' && loc.readOnly && sel.disabled && $("#po-save").disabled, "one POST: path and computer, title left to the hub");
posts()[7].rej(new Error("unknown computer"));
await tick();
assert(dlg.open && err.textContent === "unknown computer" && loc.value === " ~/out/a.html " && !loc.readOnly && !$("#po-save").disabled, "a failure keeps the draft");
loc.value = "https://docs.example.com/x";
name.value = " Docs ";
$("#po-form").oninput();
assert(sel.hidden && err.textContent === "" && picked.join() === "true", "an address needs no computer; its picker button hides too");
$("#po-form").oninput();
assert(picked.length === 1, "the picker button is synced only when hidden flips");
submit();
assert(JSON.stringify(posts()[8].opts.body) === '{"title":"Docs","url":"https://docs.example.com/x"}', "an address goes alone");
posts()[8].res({ artifacts: [A("n1", { title: "Docs", url: "https://docs.example.com/x" }), ...rows.slice(0, 4)] });
await tick();
assert(!dlg.open && sec("proj-outputs").includes('data-po-view="n1"'), "added in place");

// A session moving between projects drops what was read (常用's pins too) and asks again; a failed read never shows it again.
assert(sec("plk").includes("po-pins"), "pins before the move");
projSessionChanged({ kind: "claude", session: "s1" }, "p2", true);
assert(gets().length === 4 && sec("proj-outputs").includes("正在加载…") && !sec("proj-outputs").includes("data-po-view") && !sec("plk").includes("po-pins"), "a moved session drops the old rows and asks again");
gets()[3].rej(new Error("down"));
await tick();
assert(sec("proj-outputs").includes('role="alert">产物读取失败：down') && !sec("proj-outputs").includes("data-po-view") && !sec("plk").includes("po-pins"), "a failed read after a move shows nothing old");
click("data-po-retry");
gets()[4].res({ artifacts: rows.slice(1, 4) });
await tick();
assert(!sec("proj-outputs").includes("n1") && !sec("proj-outputs").includes('data-po-view="a1"') && sec("proj-outputs").includes('data-po-view="a2"'), "what moved away is gone");
// The directories changing asks again; the rows stay until the answer.
projUI.list = [P([{ machine: "", path: "/r/app" }, { machine: "studio", path: "/r/lib" }]), projUI.list[1]];
renderProjects();
assert(gets().length === 6 && sec("proj-outputs").includes('data-po-view="a2"'), "a directory change asks again");

// Another project: answers for the old one never land; the dialog, the removed view and undo / retry offers go; a failure offers retry.
click("data-po-removed");
click("data-po-add");
click("data-po-pin", "a2");
const lateRead = gets()[5], lateWrite = posts()[9], undo = offers.filter((x) => x.o.tag === "po");
projUI.at = "p2";
location.hash = "#/projects/p2";
renderProjects();
assert(!dlg.open && gets().length === 7 && gets()[6].path === "/api/super/projects/p2/artifacts" && sec("proj-outputs").includes("正在加载…"), "switching asks the other project");
assert(undo.length === 2 && undo.every((x) => x.gone) && !po.rmv, "the old project's offers and removed view are gone");
undo[0].o.action.run();
lateRead.res({ artifacts: rows, removed: [rows[4]] });
lateWrite.res({ artifacts: rows, removed: [rows[4]] });
await tick();
assert(posts().length === 10 && sec("proj-outputs").includes("正在加载…") && !sec("proj-outputs").includes("a2") && !sec("plk").includes("po-pins"), "late answers and a stale undo never reach the other project");
gets()[6].rej(new Error("boom <b>"));
await tick();
assert(sec("proj-outputs").includes('role="alert">产物读取失败：boom &lt;b&gt; <button type="button" class="btn small" data-po-retry>重试</button>'), "a failure offers retry");
click("data-po-retry");
gets()[7].res({ artifacts: [] });
await tick();
assert(sec("proj-outputs").includes('<p class="pa-hint">还没有产物</p>'), "empty overview");

// Leaving and sign-out drop the list and answers in flight.
click("data-pa-tab", "resources");
assert(sec("proj-outputs").includes("<h2>全部产物</h2>") && sec("proj-outputs").includes("data-po-removed>已移除</button>"), "the other project starts on all outputs");
click("data-po-refresh");
const late = gets().at(-1);
location.hash = "#/calico";
win.hashchange();
late.res({ artifacts: rows });
await tick();
assert(po.pid === "" && po.list === null, "leaving drops the list and a late answer");
location.hash = "#/projects/p2";
renderProjects();
assert(gets().at(-1).path === "/api/super/projects/p2/artifacts" && body.html.includes('data-pa-tab="overview" aria-pressed="true"'), "coming back asks again");
click("data-pa-tab", "resources");
gets().at(-1).res({ artifacts: [] });
await tick();
assert(sec("proj-outputs").includes("会话交付的文件会自动收集到这里"), "empty resources page");

// Versions: a group is one line (its newest; numbered names by number) with its count, opening the dialog; a file is
// read only there, on its own computer and path; an older version shows, opens and is quoted only once proven
// unchanged since delivery; switching, closing and slow reads never mix versions; actions name their version.
const S = { kind: "claude", session: "s9", title: "Build site" };
const vrows = [
  A("v2", { path: "/r/app/out/site-v2.html", group: "g1", at: iso(10), source: S }),
  A("d2", { title: "Deck\nnew", path: "/r/app/deck.md", machine: "studio", group: "g2", at: iso(20), previousAt: iso(500) }),
  A("u1", { title: "Spec", url: "https://ex.com/spec", at: iso(30) }),
  A("v1", { path: "/r/app/out/site-v1.html", group: "g1", at: iso(100), source: S }),
  A("i1", { path: "/x/shot.png", machine: "studio", at: iso(150), pinned: true }),
  A("d1", { title: "Deck", path: "/r/app/deck.md", machine: "studio", group: "g2", at: iso(200) }),
  A("o1", { path: "/x/notes.pdf", machine: "gone-mac", at: iso(300) }),
];
const atMs = (id) => Date.parse(vrows.find((x) => x.id === id).at), pv = (id) => els["#pov-" + id].innerHTML;
let nfetch = 0;
click("data-po-refresh");
gets().at(-1).res({ artifacts: vrows });
await tick();
h = sec("proj-outputs");
assert((h.match(/class="po-row"/g) || []).length === 5 && !h.includes('data-po-view="v1"') && !h.includes('data-po-view="d1"') && !h.includes('data-po-vers="u1"')
  && h.includes('<div class="po-head"><button type="button" class="po-t" data-po-view="v2" aria-haspopup="dialog" title="site-v2.html\nHub · /r/app/out/site-v2.html">site-v2.html</button><button type="button" class="po-vers" data-po-vers="v2" aria-haspopup="dialog" aria-label="2 个版本 · site-v2.html">2 版</button></div>')
  && h.includes('aria-label="固定到常用 · site-v2.html · 第 2 版"') && h.includes('data-po-menu="v2" popovertarget="proj-resource-menu" aria-haspopup="menu" title="更多操作" aria-label="更多操作 · site-v2.html · 第 2 版"'), "one line per group, its newest, its count");
click("data-pa-tab", "overview");
h = sec("proj-outputs");
assert((h.match(/class="po-row"/g) || []).length === 3 && h.includes('data-po-vers="d2"') && h.includes('data-po-view="u1"') && !h.includes('data-po-view="i1"'), "the overview: the latest three groups");
click("data-pa-tab", "resources");
assert(fetches.length === 0, "nothing read before a dialog opens");

click("data-po-vers", "v2");
assert(pdlg.open && fetches.length === 1 && fetches[0].url === "/api/file?path=%2Fr%2Fapp%2Fout%2Fsite-v2.html&exact=1&as=html" && fetches[0].init.credentials === "same-origin", "opening reads the newest, exactly there");
assert(pv("head").startsWith('<h3 id="pov-title" title="site-v2.html">site-v2.html</h3>') && pv("head").includes('data-pov-unlink="v2"') && pv("head").includes('data-po-pin="v2"') && pv("head").includes('data-po-rm="v2"')
  && pv("vers").indexOf('data-pov-ver="v1" aria-pressed="false" title="第 1 版 · site-v1.html">') < pv("vers").indexOf('data-pov-ver="v2" aria-pressed="true"') && pv("box").includes('role="status">正在加载…')
  && pv("foot").includes('<button type="button" class="po-src" data-pov-src="v2" title="回到原会话">来源 · Build site</button>') && pv("foot").includes('data-pov-open="v2">打开交互稿</button>') && pv("foot").includes('data-pov-quote="v2">带到新会话</button>'), "the newest selected, oldest first, usable");
const page = '<script>parent.document.title = "x"</script><p>v2</p>';
fetches[0].res(reply(page, { "X-File-Kind": "html", "X-File-Size": "2048", "X-File-Mtime-Ms": String(atMs("v2") + 60000) }));
await tick();
assert(pv("box") === '<iframe class="pov-frame" sandbox="allow-scripts" credentialless referrerpolicy="no-referrer" tabindex="-1" title="site-v2.html"></iframe>' && frame.srcdoc === page, "real HTML only in a scripts-only sandbox");
assert(pv("info").includes('<span class="pov-tag">当前文件</span>') && pv("info").includes("交付后改过，显示的是当前文件") && pv("info").includes("2.0 KB") && pv("info").includes(">/r/app/out/site-v2.html</p>"), "the newest is the current file, changed since");

// Slow reads: switching away and back drops the older answer.
pclick("data-pov-ver", "v1");
assert(fetches[1].url === "/api/file?path=%2Fr%2Fapp%2Fout%2Fsite-v1.html&exact=1&as=html" && pv("box").includes("正在加载…") && !pv("info").includes("当前文件")
  && pv("foot").includes('data-pov-open="v1" disabled>') && pv("foot").includes('data-pov-quote="v1" disabled>') && pv("head").includes('data-po-pin="v1"') && pv("head").includes("site-v1.html · 第 1 版"), "an older version: its own file, nothing usable until checked");
pclick("data-pov-ver", "v2");
fetches[1].res(reply("<p>v1</p>", { "X-File-Kind": "html", "X-File-Mtime-Ms": String(atMs("v1")) }));
await tick();
assert(fetches.length === 3 && pv("box").includes("正在加载…") && pv("vers").includes('data-pov-ver="v2" aria-pressed="true"'), "a late read of another version never lands");
fetches[2].res(reply(page, { "X-File-Kind": "html", "X-File-Mtime-Ms": String(atMs("v2")) }));
await tick();
assert(frame.srcdoc === page && !pv("info").includes("交付后改过"), "the newest, unchanged");
pclick("data-pov-ver", "v1");
fetches[3].res(reply("<p>v1</p>", { "X-File-Kind": "html", "X-File-Mtime-Ms": String(atMs("v1") - 5000) }));
await tick();
assert(frame.srcdoc === "<p>v1</p>" && pv("info").includes("修改于") && !pv("info").includes("当前文件") && !pv("foot").includes("disabled"), "an older version proven unchanged shows");
const quoting = pclick("data-pov-quote", "v1");
assert(fetches.at(-1).url === "/api/file?path=%2Fr%2Fapp%2Fout%2Fsite-v1.html&exact=1" && fetches.at(-1).init.method === "HEAD" && !launched.length, "checked again right before");
fetches.at(-1).res(reply("", { "X-File-Mtime-Ms": String(atMs("v1") - 5000) }));
await quoting;
assert(!pdlg.open && JSON.stringify(launched) === '[[true,"p2",{"text":"产物「site-v1.html · 第 1 版」 /r/app/out/site-v1.html","machine":""}]]', "taken to a new chat: that version only, nothing sent");

// Written over after it showed: the check before opening catches it, and the read again says so; from then on
// it is neither shown, opened nor quoted as that version.
click("data-po-view", "v2");
pclick("data-pov-ver", "v1");
fetches.at(-1).res(reply("<p>v1</p>", { "X-File-Kind": "html", "X-File-Mtime-Ms": String(atMs("v1")) }));
await tick();
const nf = files.length, opening = pclick("data-pov-open", "v1");
fetches.at(-1).res(reply("", { "X-File-Mtime-Ms": String(atMs("v1") + 10000) }));
await opening;
assert(pdlg.open && files.length === nf && fetches.at(-1).url.endsWith("site-v1.html&exact=1&as=html") && !fetches.at(-1).init.method, "written over since: not opened, read again");
fetches.at(-1).res(reply("<p>now</p>", { "X-File-Kind": "html", "X-File-Mtime-Ms": String(atMs("v1") + 10000) }));
await tick();
assert(pv("box").includes('role="alert"') && pv("box").includes("这一版已无法查看。文件在交付后已修改，无法核实原内容") && !pv("box").includes("iframe") && pv("foot").includes('data-pov-open="v1" disabled'), "changed since: said, not shown");
nfetch = fetches.length;
await pclick("data-pov-open", "v1");
await pclick("data-pov-quote", "v1");
assert(pdlg.open && files.length === nf && launched.length === 1 && fetches.length === nfetch, "nor opened or quoted");
await pclick("data-pov-close");
assert(!pdlg.open && pv("box") === "" && pv("head") === "", "closing drops the preview");
click("data-po-view", "v2");
pclick("data-pov-ver", "v1");
fetches.at(-1).res(reply("<p>v1</p>", { "X-File-Kind": "html" }));
fetches.at(-2).res(reply(page, { "X-File-Kind": "html" }));
await tick();
assert(pv("box").includes("这一版已无法查看。这台电脑没有给出修改时间，无法确认还是这一版") && pv("foot").includes('data-pov-quote="v1" disabled'), "no change time: not taken as that version");
pclick("data-pov-ver", "v2");
await pclick("data-pov-open", "v2");
assert(!pdlg.open && JSON.stringify(files.at(-1)) === '["/r/app/out/site-v2.html",{"onlyMachine":""}]', "the newest opens in the viewer, on its own computer");

// Another computer's text; one written over at the same path is never read; quotes are one clean line.
click("data-po-view", "d2");
assert(fetches.at(-1).url === "/api/file?path=%2Fr%2Fapp%2Fdeck.md&machine=studio&exact=1" && pv("info").includes("也交付过文件，未保存当时的内容") && pv("foot").includes('<span class="pov-src">手动添加</span>'), "its own computer; an earlier delivery at its path said");
fetches.at(-1).res(reply("# hi <b>", { "X-File-Kind": "text", "X-File-Mtime-Ms": String(atMs("d2")) }));
await tick();
assert(pv("box") === '<pre class="pov-text"># hi &lt;b&gt;</pre>', "text, escaped");
nfetch = fetches.length;
pclick("data-pov-ver", "d1");
assert(fetches.length === nfetch && pv("box").includes("这一版已无法查看。后来的版本写到了同一个路径，这一版已被覆盖") && pv("foot").includes('data-pov-quote="d1" disabled'), "written over at its path: not read");
pclick("data-pov-ver", "d2");
await pclick("data-pov-quote", "d2");
assert(JSON.stringify(launched.at(-1)) === '[true,"p2",{"text":"产物「Deck new · 第 2 版」 /r/app/deck.md","machine":"studio"}]', "one clean line, with its computer");

// An address: shown, never fetched; links to others (whole paths, filtered), one write at a time; unlink.
nfetch = fetches.length;
click("data-po-view", "u1");
assert(fetches.length === nfetch && pv("box").includes('<p class="mono">https://ex.com/spec</p>') && pv("vers") === "" && !pv("head").includes("data-pov-unlink")
  && pv("foot").includes('<a class="btn" href="https://ex.com/spec" target="_blank" rel="noopener noreferrer" data-pov-open="u1">打开原件</a>'), "an address is only shown");
pclick("data-pov-link");
assert(!els["#pov-pick"].hidden && pv("cands").includes('<button type="button" data-pov-cand="v1"><span>site-v1.html · 第 1 版</span><small class="mono">Hub · /r/app/out/site-v1.html</small></button>') && pv("cands").includes('data-pov-cand="o1"') && !pv("cands").includes('data-pov-cand="u1"'), "linking lists the others with their whole paths");
els["#pov-q"].value = "DECK";
els["#pov-q"].oninput();
assert(pv("cands").includes('data-pov-cand="d2"') && pv("cands").includes('data-pov-cand="d1"') && !pv("cands").includes('data-pov-cand="v1"'), "filtered");
let np = posts().length;
const linking = pclick("data-pov-cand", "d2");
assert(posts().length === np + 1 && JSON.stringify(posts().at(-1).opts.body) === '{"id":"u1","linkWith":"d2"}', "links the shown version with the picked one");
await pclick("data-pov-cand", "d1");
assert(posts().length === np + 1 && els["#pov-err"].textContent === "上一项改动还在保存", "one write at a time");
const linked = vrows.map((x) => (x.id === "u1" ? { ...x, group: "g2" } : x));
posts().at(-1).res({ artifacts: linked });
await linking;
assert(els["#pov-pick"].hidden && els["#pov-err"].textContent === "" && (pv("vers").match(/data-pov-ver=/g) || []).length === 3 && pv("vers").includes('data-pov-ver="u1" aria-pressed="true"') && pv("head").includes('data-pov-unlink="u1"'), "linked: still on it, one of three");
const unlinking = pclick("data-pov-unlink", "u1");
assert(JSON.stringify(posts().at(-1).opts.body) === '{"id":"u1","unlink":true}', "unlinks it alone");
posts().at(-1).rej(new Error("nope"));
await unlinking;
assert(els["#pov-err"].textContent === "解除关联失败（nope）" && pv("vers").includes('data-pov-ver="u1"'), "a failed unlink says so");

// Pin and remove act on the selected version only; removed, the dialog closes so its undo offer can be reached.
pclick("data-pov-ver", "d1");
np = posts().length;
pclick("data-po-pin", "d2");
assert(posts().length === np, "a control drawn for another version does nothing");
pclick("data-po-pin", "d1");
assert(JSON.stringify(posts().at(-1).opts.body) === '{"id":"d1","pinned":true}', "pins the selected version");
posts().at(-1).res({ artifacts: linked.map((x) => (x.id === "d1" ? { ...x, pinned: true } : x)) });
await tick();
assert(pv("head").includes('data-po-pin="d1" aria-pressed="true"'), "pinned");
assert(sec("plk").includes('class="plk-link" data-po-view="d1" aria-haspopup="dialog"') && sec("plk").includes(">Deck · 第 1 版</span>") && !sec("plk").includes('data-po-open="d1"'), "常用: a pinned version opens its dialog, never the file");
const removing = pclick("data-po-rm", "d1");
await tick();
assert(asked === "从项目资料中移除「Deck · 第 1 版」？只移除这条记录，不会删除原文件。" && JSON.stringify(posts().at(-1).opts.body) === '{"id":"d1","remove":true}', "removal names the version");
posts().at(-1).res({ artifacts: linked.filter((x) => x.id !== "d1"), removed: [vrows[5]] });
await removing;
assert(!pdlg.open && offers.at(-1).m === "已移除「Deck · 第 1 版」" && !sec("proj-outputs").includes('data-po-view="d1"'), "removed: closed, undo offered");

// A picture as one; its blob URL goes with the dialog. An offline computer is never asked (nor any other).
click("data-po-view", "i1");
assert(fetches.at(-1).url === "/api/file?path=%2Fx%2Fshot.png&machine=studio&exact=1&as=image", "a picture is read as one");
fetches.at(-1).res(reply("PNG", { "X-File-Kind": "image", "X-File-Mtime-Ms": "1" }));
await tick();
const src = "blob:u" + blobs;
assert(pv("box") === '<img src="' + src + '" alt="shot.png">', "a picture");
await pclick("data-pov-close");
assert(revoked.includes(src), "its blob URL goes");
nfetch = fetches.length;
click("data-po-view", "o1");
assert(fetches.length === nfetch && pv("box").includes("gone-mac 不在线，读不到这个文件") && !pv("box").includes("这一版已无法查看"), "an offline computer is not asked");

click("data-po-add");
resetProjects();
assert(!dlg.open && !pdlg.open && pv("box") === "" && po.pid === "" && po.list === null, "sign-out closes the dialogs and drops the list");
`
