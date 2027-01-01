package web

import (
	"strings"
	"testing"
)

// 07h-project-activity.js with the real 07d/07e page in node over a string-backed DOM: a home with tabs only on real
// projects (overview: the latest session, live follow-ups, directories, 07j's links; resources), one GET per page
// entry or directory change, escaping, the timeline's groups / filters / sources,
// the commit dialog's own query, retry and stale answers, failures keeping what was read, recorded sessions and
// cached commits as marked history (moves ask nothing), follow-ups and timeline rows keyed (unchanged rows keep their
// nodes, also over full repaints), and directory changes / leaving / sign-out dropping data, dialog and late answers.
func TestProjectActivityBehavior(t *testing.T) {
	t.Parallel()
	var src strings.Builder
	src.WriteString("const __S = { get view() { return view; } };\n")
	for _, name := range []string{"js/07d-projects.js", "js/07e-project-sessions.js", "js/07h-project-shared.js", "js/07h-project-activity.js"} {
		b, err := rawFS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		src.Write(b)
		src.WriteString("\n")
	}
	script := "(async () => {\n" + projActivityStubs + src.String() + projActivityChecks +
		"\n})().then(() => process.stdout.write(\"ok\"), (e) => { process.stdout.write(\"FAIL \" + (e && e.stack || e)); process.exitCode = 1; });\n"
	out, err := runNodeScriptOutput(t, "", script)
	if err != nil || !strings.HasSuffix(strings.TrimSpace(string(out)), "ok") {
		t.Fatalf("project activity checks failed: %v\n%s", err, out)
	}
}

// Stand-ins for 00/11a helpers and a DOM whose elements are slices of an HTML string.
const projActivityStubs = `
const assert = (c, m) => { if (!c) throw new Error("FAIL: " + m); };
const inlineDirPick = () => null;
const esc = (v) => String(v ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const tx = (k, zh, vars) => String(zh).replace(/\{(\w+)\}/g, (m, n) => (vars && vars[n] != null ? String(vars[n]) : m));
const tick = () => new Promise((r) => setImmediate(r));
let view = "projects", focused = null;
const location = { hash: "#/projects/p1" };
const document = { get activeElement() { return focused; }, body: {} };
const state = { ok: true, machines: [{ local: true, id: "", name: "mbp" }, { id: "studio", name: "Studio", online: false }] };
const KIND_LABEL = { claude: "Claude Code" };
const engineGlyph = (k) => "<g>" + k + "</g>";
const calls = [], entered = [], win = {};
const api = (path, opts) => new Promise((res, rej) => calls.push({ path, opts, res, rej }));
const gets = (kind) => calls.filter((c) => c.path.startsWith("/api/super/" + kind + "?"));
const toast = () => {};
const projEnterSession = (s) => entered.push(s);
const projCloseSessionMenus = () => {};
// 07j's and 07k's blocks: which project and mode the page asks for; resets counted.
let linkResets = 0, outResets = 0;
const projLinksHTML = (p, editing) => '<section class="plk">links ' + p.id + " " + editing + "</section>";
const projLinksReset = () => { linkResets++; };
const projOutputsHTML = (p, all) => '<section class="proj-outputs">outputs ' + p.id + " " + all + "</section>";
const projOutputsReset = () => { outResets++; };
const addEventListener = (t, f) => { win[t] = f; };
const el = (sel) => ({ sel, focus() { focused = this; } });
function find(html, s) {
  const m = /^\[([\w-]+)(?:="([^"]*)")?\]$/.exec(s);
  return m && html.includes(m[2] === undefined ? " " + m[1] : m[1] + '="' + m[2] + '"') ? el(s) : null;
}
// The part of host.html between open and close, read and written as innerHTML.
function part(host, open, close) {
  if (!host.html.includes(open)) return null;
  const at = () => { const i = host.html.indexOf(open) + open.length; return [i, host.html.indexOf(close, i)]; };
  return { isConnected: true, contains: () => false, querySelector: (s) => find(host.html, s), querySelectorAll: () => [],
    get parentElement() { return host.html.indexOf(open) < host.html.indexOf('<section class="plk">') ? "main" : "side"; },
    get innerHTML() { const [i, j] = at(); return host.html.slice(i, j); },
    set innerHTML(v) { const [i, j] = at(); host.html = host.html.slice(0, i) + v + host.html.slice(j); } };
}
const body = { html: "", on: {}, scrollTop: 0, textContent: "", contains: () => false, querySelectorAll: () => [],
  get innerHTML() { return this.html; }, set innerHTML(v) { this.html = v; },
  addEventListener(t, f) { (this.on[t] = this.on[t] || []).push(f); },
  querySelector(s) { const m = /^\.(pa-follow|pa-activity)$/.exec(s); return m ? part(this, '<section class="' + m[1] + '">', "</section>") : find(this.html, s); } };
const dlg = { html: "", open: false, on: {},
  get innerHTML() { return this.html; }, set innerHTML(v) { this.html = v; },
  addEventListener(t, f) { this.on[t] = f; }, showModal() { this.open = true; }, close() { if (!this.open) return; this.open = false; this.on.close(); },
  querySelector(s) { return s === ".sheet-body" ? part(this, '<div class="sheet-body">', "</div><footer") : find(this.html, s); } };
// Model the two places a live follow-up section can occupy in the overview.
function moveFollow(el, before) {
  const html = '<section class="pa-follow">' + el.innerHTML + '</section>';
  body.html = body.html.replace(html, "").replace('<section class="' + before + '">', (tag) => html + tag);
}
const $ = (s) => s === ".pa-activity" || s === ".pa-follow" ? body.querySelector(s) : ({
  "#projects-body": body, "#proj-commit": dlg,
  ".pa-overview section": { parentElement: "main", after: (el) => moveFollow(el, "proj-outputs") },
  ".pa-dirs": { parentElement: "side", before: (el) => moveFollow(el, "pa-dirs") },
}[s] || null);
function target(attr, v) {
  const t = { dataset: { [attr.slice(5).replace(/-(\w)/g, (m, c) => c.toUpperCase())]: v }, closest: (s) => (s.includes("[" + attr + "]") ? t : null) };
  return t;
}
const click = (attr, v = "") => { for (const f of body.on.click) f({ target: target(attr, v) }); };
const dlgClick = (attr) => dlg.on.click({ target: target(attr, "") });
const sectionOf = (cls) => part(body, '<section class="' + cls + '">', "</section>")?.innerHTML || "";
const count = (h, s) => h.split(s).length - 1;
// 01's patchKeyedList over the string DOM: the rows are written whole, a shell holding its own (kids); patched keeps each list.
const patched = [];
const flat = (items) => items.map((it) => (it.kids ? it.html.replace(/<\/\w+>$/, (end) => flat(it.kids) + end) : it.html)).join("");
const patchKeyedList = (box, items) => { patched.push(items); box.innerHTML = flat(items); };
`

const projActivityChecks = `
const now = new Date().toISOString(), y = new Date();
y.setDate(y.getDate() - 1);
y.setHours(12, 0, 0, 0);
projUI.list = [{ id: "p1", n: 1, name: "Alpha", directories: [{ machine: "", path: "/r/app" }, { machine: "studio", path: "/r/lib" }] }];
projUI.sessions = [
  { kind: "claude", session: "s1", project: "p1", title: "Fix <x>", status: "work", cwd: "/r/app", updated: now },
  { kind: "claude", session: "s2", project: "p1", title: "Old", status: "done", updated: "2020-01-01T12:00:00Z" },
  { kind: "claude", session: "s3", project: "", title: "Elsewhere", updated: now },
];

// Uncategorized keeps its page and asks nothing.
projUI.at = "inbox";
renderProjects();
assert(body.html.includes("<h2>会话<span class=\"proj-count\">1</span></h2>") && !body.html.includes("pa-tabs") && !calls.length, "uncategorized unchanged");

// A real project: its home opens on the overview (no session list), commits are asked once.
projUI.at = "p1";
renderProjects();
renderProjects();
let h = body.html, a = gets("project-activity");
assert(h.includes('<div class="pa-tabs"><button type="button" data-pa-tab="overview" aria-pressed="true">概览<span class="pa-line"></span></button><button type="button" data-pa-tab="resources" aria-pressed="false">资料</button><button type="button" data-pa-tab="activity" aria-pressed="false">活动</button></div><div class="pa-overview">'), "tabs");
assert(h.includes('<div class="proj-page proj-detail proj-home">') && h.includes('<span class="proj-ico proj-c0">') && h.includes('data-proj-edit="p1">项目设置</button>') && h.includes("data-proj-launch")
  && !h.includes("proj-q") && !h.includes("proj-cols") && !h.includes("提交"), "home head; no session list or commits on the overview");
assert(a.length === 1 && a[0].path === "/api/super/project-activity?project=p1" && a[0].opts.local === true, "one GET to this hub per entry");
// Overview: the newest session (title, agent, branch-less, time) continues in place; links read-only; directories; follow-ups by live status.
assert(h.includes('<div class="pa-last"><h3 title="Fix &lt;x&gt;">Fix &lt;x&gt;</h3>') && h.includes("<span>Claude Code</span>") && h.includes(">今天 ") && !h.includes("Old</h3>"), "the latest session");
assert(h.includes('<section class="plk">links p1 false</section><section class="pa-follow">') && h.includes("没有待确认或出错的会话") && h.includes("/r/app")
  && h.includes('</div></section><section class="proj-outputs">outputs p1 false</section></div><div><section class="plk">'), "empty follow-ups below links; the latest outputs under where work stopped");
click("data-pa-resume");
assert(entered.length === 1 && entered[0].session === "s1", "continue opens the latest session");
// What the session store lists live of s2 now (11a projLive's facts).
projLiveSet([{ o: { kind: "claude", session: "s2", pane_id: "7" }, st: "confirm", name: "", duty: true, t: 0, sig: "" }], true);
h = sectionOf("pa-follow");
assert(body.html.includes('</div></section><section class="pa-follow">' + h + '</section><section class="proj-outputs">'), "a live follow-up moves before the latest outputs");
assert(h.includes('需要跟进<span class="proj-count">1</span>') && h.includes('<li><button type="button" data-pa-follow="0"><span class="dot blocked" aria-hidden="true"></span><span>Old</span><span class="pa-status" data-proj-status="confirm">待确认</span>') && !h.includes("Fix"), "a session waiting for a reply shows, live, with its visible status");
click("data-pa-follow", "0");
assert(entered.length === 2 && entered[1].session === "s2", "a follow-up opens itself");
projLiveSet([], true);
assert(body.html.includes('links p1 false</section><section class="pa-follow">') && sectionOf("pa-follow").includes("没有待确认或出错的会话")
  && !sectionOf("pa-follow").includes("proj-count") && projUI.sessions[1].status === "done", "the last follow-up clears and the hint returns below links");
entered.length = 0;
click("data-pa-tab", "resources");
h = body.html;
assert(h.includes('data-pa-tab="resources" aria-pressed="true"') && h.includes('<div class="shelf"><section class="plk">links p1 true</section><section class="proj-outputs">outputs p1 true</section></div>'), "resources: editable links, all outputs");
click("data-pa-tab", "overview");
// Follow-ups are keyed rows: an index stays out of a row's sig, so one joining above only moves the other.
const fRows = () => new Map(patched.at(-1).find((it) => it.key === "ul")?.kids.map((r) => [r.key, r.sig]));
projUI.sessions[1].status = "error";
paPaint();
const f0 = fRows();
projUI.sessions[0].status = "confirm";
paPaint();
const f1 = fRows();
assert(f0.size === 1 && f1.size === 2 && [...f0].every(([k, v]) => f1.get(k) === v) && sectionOf("pa-follow").includes('data-pa-follow="1"><span class="dot error"'), "a follow-up above moves the other as it was");
assert(sectionOf("pa-follow").includes('需要跟进<span class="proj-count">2</span>') && sectionOf("pa-follow").includes('data-proj-status="error">出错</span>'), "the count and error label track live changes");
projUI.sessions[0].status = "work";
projUI.sessions[1].status = "done";
paPaint();

const H = (c, n = 40) => c.repeat(n);
// Local noon, so the shown day holds in every time zone.
const noon = (d) => new Date(2020, 0, d, 12).toISOString();
const cA = { machine: "", path: "/r/app", hash: H("a"), title: "<img src=x onerror=1>", time: now, branch: "main" };
const cB = { machine: "studio", path: "/r/lib", hash: H("b", 64), title: "Lib", time: y.toISOString(), branch: "HEAD" };
const cC = { machine: "", path: "/r/app", hash: H("c"), title: "", time: noon(2), cached: true };
a[0].res({ commits: [cC, cB, cA, { path: "/r/app", hash: "zz", title: "bad" }, { machine: "studio", path: "/r/app", hash: H("d"), title: "unlinked", time: now }],
  unavailable: [{ machine: "studio", path: "/r/off" }], limit: 50, more: true });
await tick();
assert(!body.html.includes("data-pa-commit"), "commits stay off the overview");

// Activity replaces the overview; data this fresh is not asked again.
click("data-pa-tab", "activity");
h = body.html;
assert(!h.includes("pa-overview") && h.includes('data-pa-tab="activity" aria-pressed="true"') && gets("project-activity").length === 1, "activity tab");
assert(h.slice(h.indexOf('data-pa-commit="0"'), h.indexOf('data-pa-commit="1"')).includes('<b title="&lt;img src=x onerror=1&gt;">&lt;img src=x onerror=1&gt;</b>') && !h.includes("<img"), "newest first, escaped");
assert(h.includes('<b title="">ccccccc</b><small><span class="mono">ccccccc</span><span class="proj-tag" title="目录暂时读不到，这是上次记录的提交">上次记录</span>')
  && !h.includes('data-pa-commit="3"') && !h.includes("unlinked"), "a cached one marked; a bad hash and an unlinked folder dropped");
assert(h.includes('<p class="pa-note" title="Studio · /r/off">电脑离线，暂时读不到 1 个目录的提交 <button type="button" class="btn small" data-pa-refresh>重试</button></p>'), "offline folders said, with retry");
assert(h.includes('data-pa-filter="all" aria-pressed="true">全部<span>5</span>') && h.includes('data-pa-filter="sessions" aria-pressed="false">会话<span>2</span>') && h.includes(">提交<span>3</span>"), "filter counts");
assert(h.includes("每个仓库只显示最近 50 条提交") && h.includes('<h3 class="proj-day">今天 <span class="proj-count">2</span></h3><div class="pa-time">')
  && h.includes('<h3 class="proj-day">昨天 <span class="proj-count">1</span></h3>') && h.includes('<h3 class="proj-day">更早 <span class="proj-count">2</span></h3>'), "days with counts, the cap said");
assert(h.includes('<span class="pa-node is-commit"></span>') && h.includes("<span>main</span>") && h.includes("<span>detached</span>") && h.includes('title="Studio · /r/lib">Studio · lib</span>') && h.includes(">mbp · app</span>"), "branches and sources");
assert(h.includes('data-pa-session="0"') && h.includes("Fix &lt;x&gt;") && h.includes('</small></span><span class="pa-status" data-proj-status="work"><span class="dot working" aria-hidden="true"></span>进行中'), "session rows with a separate status column");
assert(h.includes('<small>2020</small>1/2</time>'), "an earlier year fits above the month and day");
click("data-pa-session", "1");
assert(entered.length === 1 && entered[0].session === "s2", "a listed session opens itself");
// Timeline rows are keyed too: 07d's full repaint fills the section once, every row as it was; a session joining above
// moves the others' indexes, not their sigs; a changed row alone changes; the section kept from before takes an empty one's place.
const tRows = () => new Map(patched.at(-1).filter((it) => it.kids && it.key[0] === "t").flatMap((it) => it.kids).map((r) => [r.key, r.sig]));
const t0 = tRows(), np = patched.length;
renderProjects();
assert(patched.length === np + 1 && [...tRows()].join() === [...t0].join(), "a full repaint: one fill, every row as it was");
projUI.sessions.unshift({ kind: "claude", session: "s4", project: "p1", title: "New", status: "work", updated: now });
paPaint();
const t1 = tRows();
assert(t1.size === t0.size + 1 && [...t0].every(([k, v]) => t1.get(k) === v) && sectionOf("pa-activity").includes('data-pa-session="2"'), "a row above: indexes move, sigs stay");
projUI.sessions[2].title = "Old 2";
paPaint();
assert([...tRows()].filter(([k, v]) => t1.get(k) !== v).map(([k]) => k).join() === "s:claude\n\ns2", "a changed row alone changes");
projUI.sessions.shift();
projUI.sessions[1].title = "Old";
const kept = { className: "pa-activity", isConnected: false }, shell = { className: "pa-activity", replaceWith(k) { this.by = k; } };
paUI.box = kept;
assert(paFill(shell) === kept && shell.by === kept && paUI.box === kept && kept.innerHTML.includes('data-pa-session="1"'), "the kept section takes the empty one's place, patched");
click("data-pa-filter", "commits");
h = sectionOf("pa-activity");
assert(h.includes('data-pa-filter="commits" aria-pressed="true"') && !h.includes("data-pa-session") && count(h, 'class="pa-item"') === 3, "commits only");

// Commit details: the listed commit's own project, computer, path and hash; failure, retry, files.
click("data-pa-commit", "1");
assert(dlg.open && dlg.html.includes('<h3 id="pa-title" title="Lib">Lib</h3>') && dlg.html.includes(cB.hash) && dlg.html.includes("包含这个提交的工作树分支之一") && dlg.html.includes("正在读取改动…") && !dlg.html.includes("上次记录的提交"), "dialog opens loading");
let g = gets("project-commit");
assert(g.length === 1 && [...new URLSearchParams(g[0].path.split("?")[1])].join("|") === "project,p1|machine,studio|path,/r/lib|hash," + cB.hash, "query");
g[0].rej(new Error("boom <b>"));
await tick();
assert(dlg.html.includes('role="alert">改动读取失败：boom &lt;b&gt; <button type="button" class="btn small" data-pa-files>重试</button>'), "failure offers retry");
dlgClick("data-pa-files");
g = gets("project-commit");
assert(g.length === 2 && dlg.html.includes("正在读取改动…"), "retry asks again");
g[1].res({ files: [{ path: "a<b>.go", added: 3, deleted: 1 }, { path: "img.png", binary: true }, { path: "c.go", added: "2", deleted: -1 }] });
await tick();
assert(dlg.html.includes('<div class="pa-stats"><b>改动 3 个文件</b><span class="pa-add">+5</span><span class="pa-del">−1</span><span class="pa-bin">1 个二进制文件</span></div>')
  && dlg.html.includes('<li><span class="mono" title="a&lt;b&gt;.go">a&lt;b&gt;.go</span><span class="pa-add">+3</span><span class="pa-del">−1</span></li>') && dlg.html.includes('img.png</span><span class="pa-bin">二进制</span>'), "files and totals");
dlgClick("data-pa-close");
assert(!dlg.open && dlg.html === "", "closes");
click("data-pa-commit", "0");
click("data-pa-commit", "2");
g = gets("project-commit");
g[3].res({});
g[2].res({ files: [{ path: "late.go", added: 1, deleted: 0 }] });
await tick();
assert(dlg.html.includes(cC.hash) && dlg.html.includes("空提交，没有改动文件") && !dlg.html.includes("late.go"), "empty commit; another commit's late answer dropped");
assert(dlg.html.includes("<small>目录暂时读不到，这是上次记录的提交</small>"), "a cached commit's details are marked");
dlg.close();

// Refresh asks commits and sessions again: a failure keeps what was read; recorded sessions are history only.
click("data-pa-refresh");
a = gets("project-activity");
const sGets = () => calls.filter((c) => c.path === "/api/super/project-sessions"), sg = sGets();
assert(a.length === 2 && sg.length === 1 && sectionOf("pa-activity").includes("刷新中…"), "refresh asks again");
const gone = { kind: "claude", session: "s9", project: "p1", title: "Gone <r>", updated: noon(3) };
sg[0].res({ sessions: projUI.sessions, recorded: [gone, { kind: "claude", session: "s1", project: "p1", title: "dup" }, { kind: "claude", session: "x", project: "p9", title: "Other", updated: now }] });
a[1].rej(new Error("down"));
await tick();
h = sectionOf("pa-activity");
assert(h.includes("刷新失败，显示的是上次的结果：down") && count(h, 'class="pa-item"') === 3 && h.includes("上次记录</span>"), "failure keeps the results");
click("data-pa-filter", "all");
h = sectionOf("pa-activity");
assert(h.includes('<div class="pa-item" tabindex="-1">') && h.includes("Gone &lt;r&gt;") && h.includes(">历史记录</span>") && !h.includes('title="dup"')
  && count(h, "data-pa-session=") === 2 && h.includes('data-pa-filter="sessions" aria-pressed="false">会话<span>3</span>'), "recorded rows: marked, not openable, a listed one not repeated");
assert(h.indexOf('data-pa-commit="1"') < h.indexOf("Gone") && h.indexOf("Gone") < h.indexOf('data-pa-commit="2"') && !h.includes("Other"), "by time; another project's record left out");
click("data-pa-session", "1");
assert(entered.length === 2 && entered[1].session === "s2", "indexes count listed sessions only");
// Moving the listed s1 away and back asks nothing (no GET in flight) and its old record here stays gone.
projSessionChanged({ kind: "claude", session: "s1" }, "p9", true);
assert(!sectionOf("pa-activity").includes('title="dup"') && count(sectionOf("pa-activity"), "data-pa-session=") === 1, "moved away");
projSessionChanged({ kind: "claude", session: "s1" }, "p1", true);
h = sectionOf("pa-activity");
assert(sGets().length === 1 && projUI.recorded.length === 2 && !h.includes('title="dup"') && count(h, "data-pa-session=") === 2, "moved back");
const key = (closest) => ({ key: "r", target: { closest }, preventDefault() {} });
win.keydown(key((s) => (s.includes("input") ? {} : null)));
assert(gets("project-activity").length === 2, "not while typing");
win.keydown(key(() => null));
assert(gets("project-activity").length === 3 && sGets().length === 2, "R refreshes");

// A directory change drops data, answers in flight and the dialog, keeps the tab and asks again.
const pend = gets("project-activity")[2];
click("data-pa-commit", "0");
projUI.list = [{ ...projUI.list[0], directories: [{ machine: "", path: "/r/app" }] }];
renderProjects();
assert(!dlg.open && dlg.html === "" && gets("project-activity").length === 4 && body.html.includes('aria-pressed="true">活动') && sectionOf("pa-activity").includes("正在读取提交…"), "directory change");
pend.res({ commits: [cA] });
await tick();
assert(paUI.data === null, "the older answer is dropped");

// Leaving drops it all (07j's links and 07k's outputs too); coming back asks again on the overview.
const r0 = linkResets, o0 = outResets;
location.hash = "#/calico";
win.hashchange();
gets("project-activity")[3].res({ commits: [cA] });
await tick();
assert(paUI.data === null && paUI.key === "" && paUI.pid === "" && linkResets === r0 + 1 && outResets === o0 + 1, "leaving");
location.hash = "#/projects/p1";
renderProjects();
assert(gets("project-activity").length === 5 && body.html.includes('data-pa-tab="overview" aria-pressed="true"'), "back on the overview, asked again");

// The sidebar's menu opens a tab; a route reset (07e projQueryReset) goes back to the overview.
paTab("activity");
assert(body.html.includes('data-pa-tab="activity" aria-pressed="true"'), "menu tab");
projQueryReset();
renderProjects();
assert(body.html.includes('data-pa-tab="overview" aria-pressed="true"'), "query reset");

// No directories: nothing asked, the overview leads to the settings, the timeline says why.
projUI.list.push({ id: "p2", n: 2, name: "B", directories: [] });
projUI.at = "p2";
location.hash = "#/projects/p2";
renderProjects();
assert(body.html.includes('<span class="proj-ico proj-c1">') && body.html.includes('还没有关联工作目录</p><button type="button" class="btn small" data-proj-edit="p2">添加工作目录</button>'), "no directories: add one in the settings");
click("data-pa-tab", "activity");
h = sectionOf("pa-activity");
assert(gets("project-activity").length === 5 && h.includes("关联工作目录后，这里会显示 Git 提交") && h.includes("还没有活动"), "no directories");
sGets()[1].res({ sessions: projUI.sessions, recorded: [gone] });
await tick();
click("data-pa-refresh");
assert(sGets().length === 3 && gets("project-activity").length === 5, "refresh without directories still re-reads sessions");

// Sign-out.
projUI.at = "p1";
location.hash = "#/projects/p1";
renderProjects();
gets("project-activity")[5].res({ commits: [cA] });
await tick();
click("data-pa-commit", "0");
assert(dlg.open && projUI.recorded.length === 1, "dialog and a recorded row before sign-out");
resetProjects();
assert(paUI.key === "" && paUI.pid === "" && paUI.data === null && !dlg.open && projUI.recorded.length === 0, "sign-out");
`
