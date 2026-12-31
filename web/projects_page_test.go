package web

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestProjectsPageEntryAndWiring(t *testing.T) {
	t.Parallel()

	read := func(name string) string {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read web/%s: %v", name, err)
		}
		return string(b)
	}
	// The page is two modules in one scope: 07d (overview, dialog) and 07e (project pages, sessions).
	html, mod, appJS := read("index.html"), read("js/07d-projects.js")+read("js/07e-project-sessions.js"), string(AppJS())

	// The rail links directly. The expanded sidebar lists project actions in the chooser.
	side := read("js/07f-project-sidebar.js")
	if !regexp.MustCompile(`id="rail-projects" href="#/projects"`).MatchString(html) || !strings.Contains(side, `location.hash = "#/projects"`) ||
		!strings.Contains(side, `v === "create") openProjectModal()`) {
		t.Error("project navigation and creation must remain reachable")
	}
	if strings.Contains(html, `id="nav-auto"`) || strings.Contains(html, `id="nav-projects"`) {
		t.Error("duplicate sidebar entries")
	}
	if view := regexp.MustCompile(`(?s)<section\b[^>]*\bid="v-projects"[^>]*>.*?</section>`).FindString(html); !strings.Contains(view, `id="projects-body"`) {
		t.Error("web/index.html needs a #v-projects view holding #projects-body")
	}

	// Wiring: every #id the module looks up (and does not render itself) exists in index.html;
	// the router opens the page and closes its dialog on the way out; api() forwards the local flag.
	for _, m := range regexp.MustCompile(`"#([\w-]+)"`).FindAllStringSubmatch(mod, -1) {
		if attr := `id="` + m[1] + `"`; !strings.Contains(mod, attr) && !strings.Contains(html, attr) {
			t.Errorf("the projects modules use #%s but web/index.html has no such element", m[1])
		}
	}
	// The router also hands #/projects/<id> to projRoute and closes the session actions on the way out.
	for _, use := range []string{`"#/projects"`, "openProjects(", "closeProjectModal(", "projRoute(", "projCloseSessionMenus("} {
		if strings.Count(appJS, use) <= strings.Count(mod, use) {
			t.Errorf("app.js must use %s outside the projects modules", use)
		}
	}
	if !regexp.MustCompile(`routeReq\([^)]*\blocal\b`).MatchString(strings.ReplaceAll(appJS, "function routeReq(", "")) {
		t.Error("api() must pass its local option on to routeReq")
	}
}

func TestProjectsPageRuntime(t *testing.T) {
	t.Parallel()

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");

// 1. routeReq: with local set, a "!peer" mark in project text, raw or URL-encoded, never routes
//    the call to a paired hub and stays in the request untouched.
{
  const core = fs.readFileSync("js/00-core-api-pickers.js", "utf8");
  const start = core.indexOf("  const hubMarks = ");
  const fnAt = core.indexOf("  function routeReq(", start);
  const end = core.indexOf("\n  }\n", fnAt) + 4;
  assert.ok(start > 0 && fnAt > start && end > fnAt, "routeReq source located");
  const c = vm.createContext({ hubs: [{ key: "mac", url: "http://peer:7788", token: "t" }] });
  vm.runInContext(core.slice(start, end) + "\nglobalThis.routeReq = routeReq;", c);
  assert.equal(c.routeReq("/api/super/projects", { name: "a!mac" }).hub?.key, "mac", "free text still marks a remote hub by default");
  const r = c.routeReq("/api/super/projects", { name: "a!mac" }, undefined, true);
  assert.equal(r.hub, null);
  assert.equal(r.url, "/api/super/projects");
  assert.equal(r.body, JSON.stringify({ name: "a!mac" }));
  for (const idPath of ["/api/super/projects/x!mac", "/api/super/projects/x%21mac"]) {
    assert.equal(c.routeReq(idPath, {}).hub?.key, "mac", idPath);
    const l = c.routeReq(idPath, {}, undefined, true);
    assert.equal(l.hub, null, idPath);
    assert.equal(l.url, idPath);
  }
}

// 2. Projects modules (07d + 07e share one scope) against a tiny fake DOM; the page itself is projMiniDOM, its lists
//    patched by 01's real patchKeyedList (KEYED).
const src = KEYED + fs.readFileSync("js/07d-projects.js", "utf8") + fs.readFileSync("js/07e-project-sessions.js", "utf8");

const doc = dom.document, order = [];
function makeEl(id) {
  const ls = new Map(), attrs = new Map();
  const el = {
    id, value: "", disabled: false, open: false, textContent: "", innerHTML: "", dataset: {},
    addEventListener(t, f) { if (!ls.has(t)) ls.set(t, []); ls.get(t).push(f); },
    fire(t, ev = {}) { for (const f of ls.get(t) || []) f({ type: t, preventDefault() {}, ...ev }); },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    removeAttribute(k) { attrs.delete(k); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    focus() { doc.activeElement = el; },
    showModal() { el.open = true; },
    close() { if (!el.open) return; el.open = false; el.fire("close"); },
    after(x) { order.push(id + " " + x.id); }, parentNode: { prepend(x) { order.push("first " + x.id); } },
    contains: () => false, querySelector: () => null, querySelectorAll: () => [],
  };
  return el;
}
// The page's own parts are found in it (none while not shown); the rest (dialog, its fields, buttons) are fakes.
const els = new Map(), body = dom.root(), PAGE = new Set(["#proj-sbody", "#proj-q", "#proj-fbtn", "#proj-rows", "#proj-inbox"]);
const $ = (sel) => {
  if (sel === "#projects-body") return body;
  if (PAGE.has(sel)) return body.querySelector(sel);
  if (!els.has(sel)) els.set(sel, makeEl(sel));
  return els.get(sel);
};
// The sessions GET has its own queue (sCalls) so the project-list call order above stays as it was.
const calls = [], sCalls = [];
const api = (path, opts = {}) => new Promise((resolve, reject) => ((path === "/api/super/project-sessions" || path === "/api/super/project-sessions?sidebar=1") ? sCalls : calls).push({ path, opts, resolve, reject }));
// The session actions and owner menu live in another module; record how the page calls them.
const entered = [], owners = [], hooks = { closes: 0 };
const toasts = [], asked = [], went = [];
// Manual timers: flush() runs whatever debounce is still pending.
const timers = new Map();
let timerId = 0;
const flush = () => { const due = [...timers.values()]; timers.clear(); due.forEach((f) => f()); };
let picker = null, phone = false;
const ctx = vm.createContext({
  $, api, view: "projects",
  state: { ok: true, machines: [] },
  setTimeout: (f) => { timers.set(++timerId, f); return timerId; },
  clearTimeout: (id) => { timers.delete(id); },
  narrow: () => phone, dirName: (p) => p.split("/").pop(),
  inlineDirPick: (host, btn, opts) => (picker = { host, btn, opts, text: "", shown: 0, asks: 0, open() { picker.shown++; }, toggle() { picker.shown++; }, close() { picker.shown = 0; }, pending: () => !!picker.text, focus() { picker.asks++; } }),
  esc: (s) => String(s ?? "").replace(/[&<>"']/g, (ch) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[ch]),
  tx: (k, fb, vars) => String(fb).replace(/\{(\w+)\}/g, (_, n) => (vars && n in vars ? String(vars[n]) : "")),
  toast: (msg, kind) => toasts.push((kind || "") + ":" + msg),
  askUser: (q) => new Promise((answer) => asked.push({ ...q, answer })),
  location: { replace: (h) => went.push(h) },
  document: doc,
  engineDisplayName: (k) => ({ claude: "Claude", codex: "Codex" })[k] || k,
  engineGlyph: (k) => '<svg class="eng-' + k + '"></svg>',
  projEnterSession: (s) => entered.push(s),
  projChooseOwner: (s, b) => owners.push({ s, b }),
  projCloseSessionMenus: () => { hooks.closes++; },
});
vm.runInContext(src + "\n;globalThis.__p = { openProjectModal, openProjects, loadProjects, resetProjects, projRoute, loadSessions, projSessionChanged, projSessionArchived, projArchiveCheck, projStatusLabel, deleteProject, projUI };", ctx);
const P = ctx.__p;
const tick = () => new Promise((r) => setImmediate(r));
const last = () => calls[calls.length - 1];
const modal = $("#proj-modal"), form = $("#proj-form");
const nameIn = $("#proj-name"), descIn = $("#proj-desc"), save = $("#proj-save"), errBox = $("#proj-error");
const click = (el, dataset) => el.fire("click", { target: { closest: () => ({ dataset }) } });
const submit = () => form.fire("submit");

(async () => {
  // Entry paints immediately (title art + create button), then one local GET.
  P.openProjects();
  assert.match(body.innerHTML, /正在加载/);
  assert.match(body.innerHTML, /<h1>项目<\/h1>/);
  assert.match(body.innerHTML, /src="\/calico-nap\.svg"/);
  assert.match(body.innerHTML, /data-proj-new[^>]*>＋ 新建项目</);
  assert.equal(calls.length, 1);
  assert.equal(calls[0].path, "/api/super/projects");
  assert.equal(calls[0].opts.body, undefined);
  assert.equal(sCalls.length, 1, "sessions load side by side with the projects");
  assert.equal(sCalls[0].opts.body, undefined);

  // Failed first load: error + retry; retry reloads.
  calls[0].reject(new Error("boom"));
  await tick();
  assert.match(body.innerHTML, /boom/);
  assert.match(body.innerHTML, /data-proj-retry/);
  click(body, { projRetry: "" });
  assert.match(body.innerHTML, /正在加载/);
  assert.equal(calls.length, 2);

  // Stale loads never overwrite a newer answer.
  P.loadProjects();
  calls[2].resolve({ projects: [] });
  await tick();
  assert.match(body.innerHTML, /还没有项目/);
  assert.ok(body.innerHTML.match(/data-proj-new/g).length >= 2, "empty state can create");
  calls[1].resolve({ projects: [{ id: "old", name: "stale", description: "" }] });
  await tick();
  assert.doesNotMatch(body.innerHTML, /stale/);

  // The header counts real projects only. Empty descriptions leave just the name.
  P.loadProjects();
  last().resolve({ projects: [{ id: "a", name: "Alpha", description: "" }, { id: "b<", name: "<i>x</i>", description: "d & e" }] });
  await tick();
  assert.match(body.innerHTML, /data-proj-edit="a"/);
  assert.match(body.innerHTML, /全部项目 <span class="proj-count">2<\/span>[\s\S]*>会话<[\s\S]*>目录</);
  assert.match(body.innerHTML, /<b>Alpha<\/b><\/span>/);
  assert.match(body.innerHTML, /class="proj-nums"><span aria-hidden="true"><\/span><span class="proj-dn is-empty" title="0 个工作目录"/,
    "before sessions load the directory count stays in its own column");
  assert.match(body.innerHTML, /&lt;i&gt;x&lt;\/i&gt;/);
  assert.doesNotMatch(body.innerHTML, /<i>x/);
  assert.match(body.innerHTML, /d &amp; e/);

  // Deleting from the sidebar's menu asks on a page where no dialog was opened yet.
  P.deleteProject("a");
  assert.equal(asked.at(-1)?.title, "删除项目「Alpha」？");
  asked.at(-1).answer(false);
  await tick();

  // New dialog: validation never reaches the hub.
  click(body, {});
  assert.equal(modal.open, true);
  assert.equal($("#proj-modal-title").textContent, "新建项目");
  assert.equal(save.textContent, "创建");
  assert.equal(order.at(-1), "first #proj-dirs-field", "a new project starts from its directory");
  assert.equal(picker.shown, 1, "with the picker open");
  const n0 = calls.length;
  nameIn.value = "   "; submit();
  assert.equal(errBox.textContent, "请填写项目名称");
  assert.equal(nameIn.getAttribute("aria-invalid"), "true");
  nameIn.value = "a".repeat(33); submit();
  assert.equal(errBox.textContent, "名称最多 32 个字");
  nameIn.value = " ALPHA "; submit();
  assert.equal(errBox.textContent, "已有同名项目");
  nameIn.value = "Beta"; descIn.value = "x".repeat(61); submit();
  assert.equal(errBox.textContent, "简介最多 60 个字");
  assert.equal(descIn.getAttribute("aria-invalid"), "true");
  assert.equal(nameIn.getAttribute("aria-invalid"), null);
  assert.equal(doc.activeElement, descIn);
  assert.equal(calls.length, n0);
  // Live feedback: typing clears, but a duplicate shows up right away.
  nameIn.value = ""; descIn.value = ""; form.fire("input");
  assert.equal(errBox.textContent, "");
  nameIn.value = "alpha"; form.fire("input");
  assert.equal(errBox.textContent, "已有同名项目");

  // Create: 32 Unicode characters fit; trimmed draft goes to the local hub once.
  const cats = "🐱".repeat(32);
  nameIn.value = "  " + cats + "  "; descIn.value = " 猫 ";
  submit();
  assert.equal(calls.length, n0 + 1);
  assert.equal(last().path, "/api/super/projects");
  assert.equal(JSON.stringify(last().opts.body), JSON.stringify({ name: cats, description: "猫" }));
  assert.equal(save.disabled, true);
  assert.equal(nameIn.readOnly, true, "fields lock while saving");
  assert.equal(descIn.readOnly, true);
  submit(); submit();
  assert.equal(calls.length, n0 + 1, "no duplicate submit while saving");
  last().resolve({ id: "c", name: cats, description: "猫" });
  await tick();
  assert.equal(modal.open, false);
  assert.match(body.innerHTML, /data-proj-edit="c"/);
  assert.equal(doc.activeElement?.dataset?.projEdit, "c", "focus lands on the new row");

  // Edit: same dialog prefilled; own name in another case is fine; 409 keeps the dialog.
  click(body, { projEdit: "a" });
  assert.equal(modal.open, true);
  assert.equal(nameIn.value, "Alpha");
  assert.equal($("#proj-modal-title").textContent, "编辑项目");
  assert.equal(save.textContent, "保存");
  nameIn.value = "ALPHA"; submit();
  assert.equal(last().path, "/api/super/projects/a");
  last().reject(Object.assign(new Error("name taken"), { status: 409 }));
  await tick();
  assert.equal(modal.open, true);
  assert.equal(errBox.textContent, "已有同名项目");
  assert.equal(nameIn.getAttribute("aria-invalid"), "true");
  assert.equal(save.disabled, false);
  assert.equal(nameIn.readOnly, false);
  // 404: explain and refresh the list.
  submit();
  last().reject(Object.assign(new Error("not found"), { status: 404 }));
  await tick();
  assert.equal(errBox.textContent, "这个项目已不存在");
  assert.equal(last().path, "/api/super/projects");
  assert.equal(last().opts.body, undefined);
  last().resolve({ projects: [{ id: "a", n: 1, name: "Alpha", description: "" }, { id: "b<", n: 2, name: "<i>x</i>", description: "d & e" }, { id: "c", n: 3, name: cats, description: "猫" }] });
  await tick();
  $("#proj-close").fire("click");
  assert.equal(modal.open, false);

  // Cancel while saving, open another dialog: the late answer updates the list only.
  click(body, { projEdit: "b<" });
  nameIn.value = "Renamed"; submit();
  const pending = last();
  assert.equal(pending.path, "/api/super/projects/b%3C");
  $("#proj-cancel").fire("click");
  assert.equal(modal.open, false);
  click(body, {});
  nameIn.value = "Draft";
  pending.resolve({ id: "b<", name: "Renamed", description: "d & e" });
  await tick();
  assert.equal(modal.open, true);
  assert.equal(nameIn.value, "Draft");
  assert.equal(save.disabled, false);
  assert.equal(nameIn.readOnly, false);
  assert.match(body.innerHTML, /Renamed/);
  // Escape mid-save, then the save fails: tell the user without reopening anything.
  submit();
  const failing = last();
  modal.close();
  failing.reject(Object.assign(new Error("disk full"), { status: 500 }));
  await tick();
  assert.equal(modal.open, false);
  assert.ok(toasts.includes("attn:disk full"));

  // Delete, from the dialog of a project there is: the question tells where its sessions go (back to the project whose
  // folder holds them, else uncategorized); a no asks nothing of the hub.
  const del = $("#proj-del"), S = (session, project, automatic, cwd, machine) => ({ kind: "claude", session, project, automatic, cwd, machine });
  const three = [{ id: "a", n: 1, name: "Alpha", description: "" }, { id: "b<", n: 2, name: "Renamed", description: "" }, { id: "c", n: 3, name: cats, description: "猫" }];
  P.loadProjects();
  last().resolve({ projects: three });
  click(body, {});
  assert.equal(del.hidden, true);
  modal.close();
  P.deleteProject("a");
  assert.equal(asked.at(-1).text[0], "里面的会话会重新归类，对话和电脑上的文件都保留。", "sessions not listed yet");
  asked.at(-1).answer(false);
  P.loadSessions();
  sCalls.at(-1).resolve({ roots: [{ project: "a", machine: "", display: "~/w/a" }, { project: "c", machine: "", display: "~/w" }],
    sessions: [S("1", "a", "a", "~/w/a/x"), S("2", "a", "c", "~/w"), S("3", "a", "", "~/w2"), S("4", "a", "a", "~/w/a", "pc"), S("5", "c", "c", "~/w")] });
  await tick();
  click(body, { projEdit: "a" });
  assert.equal(del.hidden, false);
  const nDel = calls.length;
  del.fire("click");
  assert.equal(asked.at(-1).title, "删除项目「Alpha」？");
  assert.equal(asked.at(-1).danger, true);
  assert.equal(asked.at(-1).text.join("|"), "2 个会话移到「未归类」，2 个会话按目录归到其他项目，对话和电脑上的文件都保留。|常用链接和产物记录会一起删除，不能恢复。");
  asked.at(-1).answer(false);
  await tick();
  assert.equal(calls.length, nDel);
  assert.equal(modal.open, true);
  // A yes locks the dialog till the hub answers; a failure is said there.
  del.fire("click"); asked.at(-1).answer(true);
  await tick();
  assert.equal(last().path, "/api/super/projects/a/delete");
  assert.equal(JSON.stringify(last().opts.body), "{}");
  assert.equal(last().opts.local, true);
  assert.ok(del.disabled && save.disabled && nameIn.readOnly, "locked");
  const nQ = asked.length;
  submit(); del.fire("click");
  assert.ok(calls.length === nDel + 1 && asked.length === nQ, "one at a time");
  last().reject(Object.assign(new Error("disk full"), { status: 500 }));
  await tick();
  assert.equal(modal.open, true);
  assert.equal(errBox.textContent, "disk full");
  assert.ok(!del.disabled && !save.disabled && !nameIn.readOnly, "unlocked");
  // Done: the dialog closes, the row goes, the others keep their colors and the sessions are read anew; a list asked
  // for before can't bring it back.
  del.fire("click"); asked.at(-1).answer(true);
  await tick();
  const gone = last(), nSess = sCalls.length;
  P.loadProjects();
  const before = last();
  gone.resolve({ ok: true });
  await tick();
  before.resolve({ projects: three });
  await tick();
  assert.equal(modal.open, false);
  assert.doesNotMatch(body.innerHTML, /data-proj-edit="a"/);
  assert.match(body.innerHTML, /proj-c1"[^]*data-proj-edit="b&lt;"[^]*proj-c2"[^]*data-proj-edit="c"/);
  assert.equal(sCalls.length, nSess + 1);
  assert.equal(P.projUI.sessions.map((s) => s.project).join(), "c,c,,,c", "each where it goes, before the hub tells");
  assert.equal(P.projUI.sessions.map((s) => s.automatic).join() + "|" + P.projUI.roots.map((r) => r.project).join(), "c,c,,,c|c", "nor is the deleted one left to go to");
  assert.ok(toasts.includes(":已删除「Alpha」"));
  assert.equal(went.length, 0, "the list stays");
  // From its own page, and gone by then: the list takes its place. One with no session tells of none.
  P.projRoute("#/projects/b%3C");
  click(body, { projEdit: "b<" });
  del.fire("click");
  assert.equal(asked.at(-1).text[0], "对话和电脑上的文件都保留。");
  asked.at(-1).answer(true);
  await tick();
  last().reject(Object.assign(new Error("project not found"), { status: 404 }));
  await tick();
  assert.equal(went.join(), "#/projects");
  assert.equal(modal.open, false);
  P.projRoute("#/projects");
  P.loadProjects();
  last().resolve({ projects: three });
  await tick();

  // The project chooser’s create action works from another view; the overview later paints it from memory.
  ctx.view = "calico";
  const painted = body.innerHTML;
  P.openProjectModal();
  assert.equal(modal.open, true);
  nameIn.value = "Gamma"; descIn.value = ""; submit();
  last().resolve({ id: "g", name: "Gamma", description: "" });
  await tick();
  assert.equal(modal.open, false);
  assert.equal(body.innerHTML, painted, "hidden overview is not re-rendered");
  assert.ok(toasts.includes(":已创建项目「Gamma」"));
  ctx.view = "projects";
  P.openProjects();
  assert.match(body.innerHTML, /Gamma/);

  // Sign-out: the dialog closes, the list is forgotten, and late answers from the old session are dropped.
  const oldLoad = last();
  P.deleteProject("a"); asked.at(-1).answer(true);
  await tick();
  const oldDel = last();
  assert.equal(oldDel.path, "/api/super/projects/a/delete");
  click(body, { projEdit: "a" });
  submit();
  const oldSave = last();
  assert.notEqual(oldSave, oldLoad);
  const nCalls = calls.length, nToasts = toasts.length;
  P.resetProjects();
  assert.equal(modal.open, false);
  const nSess1 = sCalls.length;
  oldDel.resolve({ ok: true });
  oldSave.resolve({ id: "a", name: "Late", description: "" });
  oldLoad.resolve({ projects: [{ id: "z", name: "Zombie", description: "" }] });
  await tick();
  assert.doesNotMatch(body.innerHTML, /Zombie|Late/);
  assert.equal(calls.length, nCalls);
  assert.equal(sCalls.length, nSess1);
  assert.equal(toasts.length, nToasts);
  P.openProjects();
  assert.match(body.innerHTML, /正在加载/);
  assert.doesNotMatch(body.innerHTML, /Alpha|Gamma/);

  // 3. Working directories. Only this hub's own computers are offered ("" is the hub itself).
  const dirList = $("#proj-dir-list"), openBtn = $("#proj-dir-open");
  const dirAsk = (m, p) => "/api/project-dir?machine=" + encodeURIComponent(m) + "&path=" + encodeURIComponent(p);
  const pick = (path, machine = "") => picker.opts.onPick(path, machine);
  assert.deepEqual([picker.host, picker.btn], [$("#proj-dir-pick"), openBtn]);
  assert.equal(picker.opts.local, true, "the folder browser asks this hub");
  ctx.state.machines = [
    { id: "mbp", local: true, name: "mbp", alias: "MacBook" },
    { id: "studio", name: "studio", online: false },
    { id: "far!peer", name: "Far", hub: "peer", online: true },
  ];
  last().resolve({ projects: [
    { id: "a", name: "Alpha", description: "", directories: [{ machine: "", path: "/u/me/app" }, { machine: "studio", path: "/w/site" }] },
    { id: "b", name: "Beta", description: "", directories: [{ machine: "", path: "/u/me/taken" }] },
  ] });
  await tick();
  assert.match(body.innerHTML, /2 个工作目录/);
  assert.match(body.innerHTML, /1 个工作目录/);

  // New project: the picker offers this hub's own computers; what is picked is shown, named after, and checked.
  click(body, {});
  assert.equal(dirList.hidden, true);
  assert.equal(JSON.stringify(picker.opts.machines()), JSON.stringify([{ id: "", name: "MacBook", online: true }, { id: "studio", name: "studio", online: false }]));
  assert.equal(picker.opts.taken("", ["/u/me/taken-fix", "/u/me/taken"]), "已属于 Beta", "any tree of a repository counts");
  assert.equal(picker.opts.taken("studio", ["/u/me/taken"]), "", "the same path on another computer is another folder");
  assert.equal(picker.opts.stay(), true, "Escape leaves a new project's list open");
  pick("~/two");
  assert.equal(nameIn.value, "two");
  assert.equal(doc.activeElement, nameIn);
  assert.equal($("#proj-name-auto").hidden, false);
  assert.deepEqual([dirList.hidden, openBtn.hidden, picker.opts.stay()], [false, true, false]);
  assert.match(dirList.innerHTML, /~\/two[\s\S]*正在识别/);
  const askTwo = last();
  assert.equal(askTwo.path, dirAsk("", "~/two"));
  // Another takes its place, and the name follows until it is typed; the first one's late answer is dropped.
  click(dirList, { projDir: "change", i: "0" });
  assert.equal(picker.shown, 2);
  pick("~/one");
  assert.equal(nameIn.value, "one");
  askTwo.resolve({ machine: "", path: "/u/me/two", display: "~/two", status: "git", worktrees: [] });
  await tick();
  assert.doesNotMatch(dirList.innerHTML, /two/);
  nameIn.value = "Delta"; form.fire("input");
  assert.equal($("#proj-name-auto").hidden, true);
  // One that can't be linked leaves again, saying why, and the one before it is back.
  last().resolve({ machine: "", path: "/u/me/one", display: "~/one", status: "missing" });
  await tick();
  assert.equal(errBox.textContent, "~/one · 这台电脑上没有这个目录");
  assert.equal(nameIn.getAttribute("aria-invalid"), null);
  assert.match(dirList.innerHTML, /~\/two[\s\S]*Git/);
  assert.equal(nameIn.value, "Delta");
  click(dirList, { projDir: "rm", i: "0" });
  assert.deepEqual([dirList.hidden, openBtn.hidden], [true, false]);
  nameIn.value = ""; pick("~/two"); pick("~/gone");
  last().resolve({ machine: "", path: "/u/me/gone", display: "~/gone", status: "missing" });
  await tick();
  assert.equal(nameIn.value, "two", "with the name it gave");
  // A name another project has shows at once; a directory taken off is not sent.
  nameIn.value = "";
  pick("~/x/alpha");
  assert.equal(errBox.textContent, "已有同名项目");
  assert.equal($("#proj-name-auto").hidden, true);
  click(dirList, { projDir: "rm", i: "0" });
  assert.equal(dirList.hidden, true);
  // A good one is created with the project, canonical.
  nameIn.value = "Delta";
  pick("~/two");
  await tick();
  submit();
  assert.equal(JSON.stringify(last().opts.body), JSON.stringify({ name: "Delta", description: "", directories: [{ machine: "", path: "/u/me/two" }] }));
  last().resolve({ id: "d", name: "Delta", description: "", directories: [{ machine: "", path: "/u/me/two" }] });
  await tick();
  assert.equal(modal.open, false);
  // Something typed in the picker and not picked is neither sent nor dropped unsaid. On a phone nothing opens by itself.
  phone = true;
  click(body, {});
  assert.equal(picker.shown, 0);
  phone = false;
  const nTyped = calls.length;
  nameIn.value = "Typed"; picker.text = "~/projects/"; submit();
  assert.deepEqual([calls.length, picker.asks, errBox.textContent], [nTyped, 1, "目录还没选定：选一个，或按 Esc 取消"]);
  picker.text = ""; picker.shown = 1; submit();
  assert.equal(picker.shown, 0, "nothing can be picked while it saves");
  assert.equal("directories" in last().opts.body, false);
  last().reject(Object.assign(new Error("disk full"), { status: 500 }));
  await tick();
  $("#proj-cancel").fire("click");

  // Edit: each saved directory is checked once; a repo with several worktrees expands in place.
  const appGit = { machine: "", path: "/u/me/app", display: "~/app", status: "git", worktrees: [{ path: "/u/me/app", display: "~/app", branch: "main" }, { path: "/u/me/app-fix", display: "~/app-fix", branch: "fix" }] };
  const siteOff = { machine: "studio", path: "/w/site", display: "/w/site", status: "offline" };
  const nOpen = calls.length;
  click(body, { projEdit: "a" });
  assert.equal(dirList.hidden, false);
  assert.equal(order.at(-1), "#proj-desc-field #proj-dirs-field", "one being edited starts from its name");
  assert.deepEqual([picker.shown, doc.activeElement, openBtn.textContent], [0, nameIn, "添加目录"]);
  assert.deepEqual(calls.slice(nOpen).map((c) => c.path), [dirAsk("", "/u/me/app"), dirAsk("studio", "/w/site")]);
  assert.match(dirList.innerHTML, /正在识别/);
  calls[nOpen].resolve(appGit);
  calls[nOpen + 1].resolve(siteOff);
  await tick();
  for (const re of [/MacBook/, /Hub/, /studio/, /离线/, /未核验/, /2 个 worktree/]) assert.match(dirList.innerHTML, re);
  assert.doesNotMatch(dirList.innerHTML, /app-fix/);
  click(dirList, { projDir: "wt", i: "0" });
  assert.match(dirList.innerHTML, /~\/app-fix/);
  // Removing is a draft change with undo; Cancel never reaches the hub, and reopening starts clean.
  const nEdit = calls.length;
  click(dirList, { projDir: "rm", i: "1" });
  assert.match(dirList.innerHTML, /保存后移除/);
  click(dirList, { projDir: "undo", i: "1" });
  assert.doesNotMatch(dirList.innerHTML, /保存后移除/);
  click(dirList, { projDir: "rm", i: "1" });
  $("#proj-cancel").fire("click");
  assert.equal(calls.length, nEdit);
  click(body, { projEdit: "a" });
  assert.doesNotMatch(dirList.innerHTML, /保存后移除/);
  assert.equal(calls.length, nEdit + 2);
  calls[nEdit].resolve(appGit);
  calls[nEdit + 1].resolve(siteOff);
  await tick();
  // Adding: another project's directory and a sibling worktree of a listed repo leave again; one taken off comes back.
  assert.equal(picker.opts.taken("", ["/u/me/app-fix", "/u/me/app"]), "已在列表中");
  pick("~/taken");
  last().resolve({ machine: "", path: "/u/me/taken", display: "~/taken", status: "plain" });
  await tick();
  assert.equal(errBox.textContent, "~/taken · 已属于 Beta");
  pick("~/app-fix");
  last().resolve({ ...appGit, path: "/u/me/app-fix", display: "~/app-fix" });
  await tick();
  assert.equal(errBox.textContent, "~/app-fix · 已在列表中");
  click(dirList, { projDir: "rm", i: "1" });
  pick("~/site", "studio");
  last().resolve(siteOff);
  await tick();
  assert.doesNotMatch(dirList.innerHTML, /保存后移除/);
  pick("~/new");
  last().resolve({ machine: "", path: "/u/me/new", display: "~/new", status: "plain" });
  await tick();
  assert.match(dirList.innerHTML, /~\/new[\s\S]*普通目录/);
  assert.equal(nameIn.value, "Alpha", "an existing project keeps its name");
  // Save sends the whole list; a directory conflict is not a name clash, and the draft survives it.
  click(dirList, { projDir: "rm", i: "1" });
  submit();
  const dirSave = last();
  assert.equal(dirSave.path, "/api/super/projects/a");
  assert.equal(JSON.stringify(dirSave.opts.body.directories), JSON.stringify([{ machine: "", path: "/u/me/app" }, { machine: "", path: "/u/me/new" }]));
  dirSave.reject(Object.assign(new Error("~/new 已属于其他项目"), { status: 409, code: "project_directory" }));
  await tick();
  assert.equal(modal.open, true);
  assert.equal(errBox.textContent, "~/new 已属于其他项目");
  assert.equal(nameIn.getAttribute("aria-invalid"), null);
  assert.match(dirList.innerHTML, /~\/new/);
  submit();
  assert.equal(JSON.stringify(last().opts.body), JSON.stringify(dirSave.opts.body));
  last().resolve({ id: "a", name: "Alpha", description: "", directories: [{ machine: "", path: "/u/me/app" }, { machine: "", path: "/u/me/new" }] });
  await tick();
  assert.equal(modal.open, false);

  // Untouched directories are left out (the hub keeps them); removing them all sends [].
  click(body, { projEdit: "b" });
  nameIn.value = "Beta 2"; submit();
  assert.equal("directories" in last().opts.body, false);
  last().reject(Object.assign(new Error("disk full"), { status: 500 }));
  await tick();
  click(dirList, { projDir: "rm", i: "0" });
  submit();
  assert.equal(JSON.stringify(last().opts.body.directories), "[]");
  last().resolve({ id: "b", name: "Beta 2", description: "" });
  await tick();
  assert.equal(modal.open, false);
  // Closing the dialog drops an answer still out.
  click(body, {});
  pick("~/late");
  modal.close();
  click(body, {});
  last().resolve({ machine: "", path: "/u/me/late", display: "~/late", status: "plain" });
  await tick();
  assert.deepEqual([dirList.hidden, nameIn.value, errBox.textContent], [true, "", ""]);
  modal.close();

  // 4. Project pages. A fresh session: projects and sessions load side by side; the overview never waits for sessions.
  const sLast = () => sCalls[sCalls.length - 1];
  const sbody = { get innerHTML() { return $("#proj-sbody")?.innerHTML || ""; } };
  const rowsShown = (h) => (h.match(/data-proj-s="/g) || []).length;
  const search = (v) => body.fire("input", { target: { id: "proj-q", value: v } });
  const c0 = hooks.closes;
  P.resetProjects();
  assert.equal(hooks.closes, c0 + 1, "sign-out closes the session actions");
  const nP = calls.length, nS = sCalls.length;
  P.openProjects();
  assert.equal(calls.length, nP + 1);
  assert.equal(sCalls.length, nS + 1);
  assert.equal(sLast().path, "/api/super/project-sessions");
  last().resolve({ projects: [] });
  await tick();
  assert.match(body.innerHTML, /还没有项目/);
  assert.match(body.innerHTML, /href="#\/projects\/inbox"[\s\S]*未归类/, "uncategorized stays reachable with no projects");
  assert.doesNotMatch(body.innerHTML, /个会话/, "no counts before sessions land");
  // Sessions failing: say so, retry asks once more; the failed answer is not shown as empty.
  sLast().reject(new Error("sess boom"));
  await tick();
  assert.match(body.innerHTML, /sess boom[\s\S]*data-proj-sretry/);
  click(body, { projSretry: "" });
  assert.equal(sCalls.length, nS + 2);
  const sRetry = sLast();
  const now = new Date();
  const today = now.toISOString(), yest = new Date(now.getFullYear(), now.getMonth(), now.getDate() - 1, 12).toISOString(), old = new Date(2020, 0, 2, 9).toISOString();
  const sess = [
    { kind: "claude", machine: "", session: "c-1", title: "Fix <login>", cwd: "~/app", updated: today, status: "work", project: "a", automatic: "a", branch: "main" },
    { kind: "codex", machine: "studio", session: "x-2", title: "Site deploy", cwd: "~/site", updated: yest, status: "confirm", project: "a", automatic: "", manual: true },
    { kind: "claude", session: "c-3", title: "Old notes", cwd: "~/notes", updated: old, status: "read" },
    { kind: "codex", session: "x-4", title: "Refactor", cwd: "~/app-fix", updated: old, status: "done", project: "a", automatic: "a", branch: "HEAD" },
  ];
  P.loadProjects();
  last().resolve({ projects: [
    { id: "a", name: "Alpha", description: "", directories: [{ machine: "", path: "/u/me/app" }, { machine: "studio", path: "/w/site" }] },
    { id: "b", name: "<b>Beta</b>", description: "", directories: [] },
  ] });
  sRetry.resolve({ sessions: sess, roots: [
    { project: "a", machine: "", path: "/u/me/app", display: "~/app", status: "git", worktrees: [{ path: "/u/me/app", display: "~/app", branch: "main" }, { path: "/u/me/app-fix", display: "~/app-fix", branch: "fix" }] },
    { project: "a", machine: "studio", path: "/w/site", display: "/w/site", status: "offline" },
  ] });
  await tick();
  // Overview: whole row opens the page, editing is its own button, counts per project and uncategorized.
  assert.match(body.innerHTML, /href="#\/projects\/a"[\s\S]*3 个会话[\s\S]*2 个工作目录[\s\S]*data-proj-edit="a"/);
  assert.match(body.innerHTML, /&lt;b&gt;Beta[\s\S]*0 个会话/);
  assert.match(body.innerHTML, /href="#\/projects\/inbox"[\s\S]*1 个会话/);
  assert.doesNotMatch(body.innerHTML, /sess boom/);

  // Detail page from memory (no new requests): header, sessions grouped by day, directories on the right.
  const nReq = calls.length + sCalls.length;
  P.projRoute("#/projects/a");
  assert.equal(hooks.closes, c0 + 2, "switching pages closes the session actions");
  let page = body.innerHTML;
  for (const re of [/<h1>Alpha<\/h1>/, /href="#\/projects"/, /data-proj-edit="a"/, /id="proj-q"/, /data-proj-filter/]) assert.match(page, re);
  assert.match(page, /今天[\s\S]*Fix &lt;login&gt;[\s\S]*昨天[\s\S]*Site deploy[\s\S]*更早[\s\S]*Refactor/);
  assert.doesNotMatch(page, /Old notes|<login>/);
  assert.equal(page.match(/class="proj-tag"/g).length, 1, "only the manual session is tagged");
  assert.match(page, /data-proj-status="confirm"><span class="dot blocked"[^>]*><\/span>待确认/);
  for (const re of [/进行中/, /待确认/, /已完成/, /detached/, /class="eng-codex"/, /2 个 worktree/, /未核验/]) assert.match(page, re);
  // Statuses as the status sidebar draws them (its dot classes).
  for (const re of [/<span class="dot working" aria-hidden="true"><\/span>进行中/, /<span class="dot blocked" aria-hidden="true"><\/span>待确认/, /<span class="dot unread-done" aria-hidden="true"><\/span>已完成/]) assert.match(page, re);
  assert.doesNotMatch(page, /class="proj-wts"/);
  click(body, { projRoot: "0" });
  assert.match(body.innerHTML, /class="proj-wts"[\s\S]*fix/, "worktrees come from the same answer");
  assert.equal(calls.length + sCalls.length, nReq, "no per-directory or per-page requests");
  // A row opens its session in place. More opens its owner menu.
  click(body, { projS: "1" });
  assert.equal(entered.length, 1);
  assert.equal(entered[0], sess[1]);
  assert.doesNotMatch(page, /data-proj-peek|proj-speek/);
  assert.equal(P.projUI.rows.map((s) => s.session).join(","), "c-1,x-2,x-4");
  const moreBtn = { dataset: { projMenu: "0" } };
  body.fire("click", { target: { closest: () => moreBtn } });
  assert.equal(owners.length, 1);
  assert.equal(owners[0].s, sess[0]);
  assert.equal(owners[0].b, moreBtn);
  assert.equal(P.projStatusLabel("confirm"), "待确认");

  // Search: every word must hit title, agent, ID, directory, branch or computer name; case-insensitive.
  ctx.state.machines[1].alias = "Studio Mini";
  for (const [q, want] of [["FIX", "c-1,x-4"], ["studio deploy", "x-2"], ["mini", "x-2"], ["x-4", "x-4"], ["claude login", "c-1"], ["main", "c-1"], ["codex", "x-2,x-4"]]) {
    const n = entered.length;
    search(q);
    assert.equal(entered.length, n, q + ": searching opens nothing");
    assert.equal(P.projUI.rows.map((s) => s.session).join(","), want, q);
    click(body, { projS: "0" });
    assert.equal(entered[n], P.projUI.rows[0]);
  }
  assert.match(sbody.innerHTML, /找到 2 个会话/);
  search("nothing here");
  assert.match(sbody.innerHTML, /没有匹配的会话[\s\S]*data-proj-clear="all"/);
  click(body, { projClear: "all" });
  assert.equal($("#proj-q").value, "");
  assert.equal(rowsShown(sbody.innerHTML), 3);
  assert.doesNotMatch(sbody.innerHTML, /找到/);

  // Filters: Agent and status are multi-select (any within a group, all across groups); Clear resets both.
  click(body, { projFilter: "" });
  assert.equal($("#proj-fbtn").getAttribute("aria-expanded"), "true");
  assert.match(sbody.innerHTML, /data-proj-kind="claude"[\s\S]*data-proj-kind="codex"/);
  assert.match(sbody.innerHTML, /data-proj-st="error" aria-pressed="false"><span class="dot error" aria-hidden="true"><\/span><span>出错<\/span>[\s\S]*data-proj-st="read"[^>]*><span class="dot read-done"/, "errors filter apart, with the sidebar's dots");
  click(body, { projKind: "codex" });
  assert.match(sbody.innerHTML, /data-proj-kind="codex" aria-pressed="true"/);
  assert.match(sbody.innerHTML, /找到 2 个会话/);
  click(body, { projSt: "done" });
  assert.match(sbody.innerHTML, /找到 1 个会话[\s\S]*Refactor/);
  click(body, { projSt: "work" });
  assert.equal(rowsShown(sbody.innerHTML), 1);
  click(body, { projKind: "claude" });
  assert.match(sbody.innerHTML, /找到 2 个会话[\s\S]*Fix &lt;login&gt;[\s\S]*Refactor/);
  click(body, { projClear: "" });
  assert.equal(rowsShown(sbody.innerHTML), 3);
  assert.doesNotMatch(sbody.innerHTML, /aria-pressed="true"/);
  click(body, { projFilter: "" });
  assert.equal($("#proj-fbtn").getAttribute("aria-expanded"), "false");

  // Ownership changes from the menu update memory, counts and the list, keeping the query.
  search("site");
  assert.equal(rowsShown(sbody.innerHTML), 1);
  // A move replaces its row (07e: the hub's rows are never written).
  const moved = (k) => P.projUI.sessions.find((s) => s.session === k);
  P.projSessionChanged({ kind: "codex", machine: "studio", session: "x-2" }, null, false);
  assert.equal(moved("x-2").project, "", "restoring follows the automatic owner");
  assert.equal(moved("x-2").manual, false);
  assert.equal(sess[1].project, "a", "the hub's row stays as it came");
  assert.equal($("#proj-q").value, "site");
  assert.match(body.innerHTML, /没有匹配的会话/);
  P.projSessionChanged(sess[2], "b", true);
  assert.equal(moved("c-3").project, "b");
  assert.equal(moved("c-3").manual, true);
  assert.ok(sess[1].manual === true && !("project" in sess[2] || "manual" in sess[2]), "the hub's rows stay as they came");
  assert.equal(calls.length + sCalls.length, nReq, "no reload when nothing is in flight");
  P.projRoute("#/projects");
  assert.match(body.innerHTML, /href="#\/projects\/a"[\s\S]*2 个会话[\s\S]*&lt;b&gt;Beta[\s\S]*1 个会话[\s\S]*href="#\/projects\/inbox"[\s\S]*1 个会话/);

  // Saving changed directories re-reads the sessions once; a save without directory changes does not. The overview
  // rewrites the saved project's row only.
  const item = (id) => body.querySelector('[data-proj-edit="' + id + '"]').parentNode, itemA = item("a"), itemB = item("b"), inboxItem = $("#proj-inbox").firstElementChild;
  click(body, { projEdit: "b" });
  pick("~/b"); submit();
  assert.equal(JSON.stringify(last().opts.body.directories), JSON.stringify([{ machine: "", path: "~/b" }]));
  last().resolve({ id: "b", name: "<b>Beta</b>", description: "", directories: [{ machine: "", path: "/u/me/b" }] });
  await tick();
  assert.equal(sCalls.length, nS + 3, "saved directories re-read the sessions");
  assert.deepEqual([item("a") === itemA, item("b") === itemB, $("#proj-inbox").firstElementChild === inboxItem, /1 个工作目录/.test(item("b").innerHTML)], [true, false, true, true],
    "only the saved project's row is rewritten");
  click(body, { projEdit: "b" });
  nameIn.value = "Beta"; submit();
  last().resolve({ id: "b", name: "Beta", description: "", directories: [{ machine: "", path: "/u/me/b" }] });
  await tick();
  assert.equal(sCalls.length, nS + 3);

  // Large lists: rows come in batches of 100, while search still covers every session. The hub answers with the
  // owners it has now: x-2 back with its automatic one (none), c-3 moved to b.
  const hubSess = [sess[0], { ...sess[1], project: "", manual: false }, { ...sess[2], project: "b", manual: true }, sess[3]];
  const bulk = Array.from({ length: 230 }, (_, i) => ({ kind: "claude", session: "bulk-" + i, title: "Bulk " + i, updated: old, status: "read", project: "b", automatic: "b" }));
  sLast().resolve({ sessions: [...hubSess, ...bulk], roots: [] });
  await tick();
  P.projRoute("#/projects/b");
  page = body.innerHTML;
  assert.equal(rowsShown(page), 100);
  assert.match(page, /查看更多（还有 131 个）/);
  // Rows by key: more rows, a search, a move or a reload rewrite only the rows that changed, the rest keep their nodes;
  // each row's controls name its place in the list now (data-proj-s / -menu), so a click opens what it shows.
  const shown = () => body.querySelectorAll(".proj-srow");
  const srow = (title) => shown().find((n) => n.querySelector("b").getAttribute("title") === title);
  const at = (title) => { const [o, m] = srow(title).children; return [o.getAttribute("data-proj-s"), m.getAttribute("data-proj-menu")]; };
  const first = shown();
  body.querySelector("[data-proj-page]").focus();
  click(body, { projPage: "" });
  assert.equal(rowsShown(sbody.innerHTML), 200);
  const more = shown();
  assert.ok(first.every((n, i) => more[i] === n), "more rows: the first hundred keep their nodes");
  assert.equal(doc.activeElement, more[100].firstElementChild, "the keyboard on the first row added");
  const b10 = srow("Bulk 10");
  search("bulk 1");
  assert.deepEqual([srow("Bulk 10") === b10, at("Bulk 10"), P.projUI.rows[1].session], [true, ["1", "1"], "bulk-10"], "a search keeps the rows it shows, renumbered");
  search("bulk 229");
  assert.match(sbody.innerHTML, /找到 1 个会话[\s\S]*Bulk 229/);
  search("");
  assert.equal(rowsShown(sbody.innerHTML), 100, "a new query starts from the first batch");
  // A move off the page: the rows after it move up, renumbered, the next one joins; a reload (new objects) rewrites only
  // the row whose facts changed, the keyboard staying with its session.
  const b3 = srow("Bulk 3"), b4 = srow("Bulk 4"), b5 = srow("Bulk 5");
  P.projSessionChanged(bulk[2], "", true);
  assert.deepEqual([srow("Bulk 2"), srow("Bulk 5") === b5, at("Bulk 5"), P.projUI.rows[5].session, rowsShown(sbody.innerHTML), body.querySelector(".proj-sbar .proj-count").textContent],
    [undefined, true, ["5", "5"], "bulk-5", 100, "230"], "a move: the others keep their nodes, renumbered");
  assert.deepEqual([moved("bulk-2").project, moved("bulk-2").manual, bulk[2].project, "manual" in bulk[2]], ["", true, "b", false], "the move is on the page's row, the hub's stays as it came");
  const q = $("#proj-q");
  b4.children[1].focus();
  P.loadSessions();
  // The hub's answer, all new objects: Bulk 2 as moved out, Bulk 4 now working.
  sLast().resolve({ sessions: [...hubSess, ...bulk].map((s) => ({ ...s, ...(s === bulk[2] && { project: "", manual: true }), ...(s === bulk[4] && { status: "work" }) })), roots: [] });
  await tick();
  assert.deepEqual([srow("Bulk 3") === b3, srow("Bulk 5") === b5, srow("Bulk 4") !== b4, doc.activeElement === srow("Bulk 4").children[1], $("#proj-q") === q],
    [true, true, true, true, true], "a reload: its changed row only, the search box kept; focus on its new More button");
  // One archived from its … leaves at once and is asked for anew, the keyboard on the row now in its place.
  srow("Bulk 5").children[1].focus();
  const [ix] = at("Bulk 5"), nBefore = sCalls.length;
  P.projSessionArchived(bulk[5]);
  assert.deepEqual([srow("Bulk 5"), doc.activeElement === srow("Bulk 6").children[1], at("Bulk 6")[0], sCalls.length], [undefined, true, ix, nBefore + 1]);
  // The status lists have one archived, or back, otherwise than the rows: ask again; agreeing, or another Hub's, not.
  P.projUI.archived = [{ ...bulk[5], archived: true }];
  const asks = (x) => { const n = sCalls.length; P.projArchiveCheck([x]); return sCalls.length - n; };
  assert.deepEqual([asks({ ...bulk[5], archived: true }), asks({ ...bulk[6] }), asks({ ...bulk[5], hub: "peer" }), asks({ ...bulk[5] }), asks({ ...bulk[6], archived: true })], [0, 0, 0, 1, 1]);

  // Uncategorized explains itself; stale and signed-out answers are dropped.
  P.projRoute("#/projects/inbox");
  P.loadSessions();
  const sOld = sLast();
  P.loadSessions();
  sLast().resolve({ sessions: [], roots: [] });
  await tick();
  sOld.resolve({ sessions: [{ kind: "claude", session: "z", title: "Zombie" }] });
  await tick();
  page = body.innerHTML;
  assert.match(page, /<h1>未归类<\/h1>/);
  assert.match(page, /没有未归类的会话/);
  assert.match(page, /关于未归类/);
  assert.doesNotMatch(page, /Zombie|data-proj-edit/);
  // A session started here (07g fresh) is highlighted by the one paint its row lands in; search and
  // filters are cleared only when they would hide it, never before it lands.
  const U = P.projUI, pend = { kind: "codex", session: "", pane_id: "w7", title: "Brand new", updated: today, status: "work" };
  click(body, { projSt: "done" });
  U.fresh = "w7";
  P.loadSessions();
  sLast().resolve({ sessions: [], roots: [] });
  await tick();
  assert.ok(U.sts.has("done") && U.fresh === "w7", "no row yet: the filter and the mark stay");
  P.loadSessions();
  sLast().resolve({ sessions: [pend], roots: [] });
  await tick();
  assert.equal(U.sts.size, 0, "a filter hiding the new row is cleared");
  assert.match(body.innerHTML, /class="proj-srow is-new"[\s\S]*Brand new/);
  assert.equal(U.fresh, "", "highlighted once");
  P.loadSessions();
  sLast().resolve({ sessions: [pend], roots: [] });
  await tick();
  assert.doesNotMatch(body.innerHTML, /is-new/, "later paints do not flash it again");
  search("brand");
  U.fresh = "w7";
  P.loadSessions();
  sLast().resolve({ sessions: [pend], roots: [] });
  await tick();
  assert.equal(U.q, "brand", "a search that shows the new row stays");
  assert.match(body.innerHTML, /class="proj-srow is-new"[\s\S]*Brand new/);
  assert.equal(U.fresh, "");
  P.loadSessions();
  const sLate = sLast();
  P.resetProjects();
  sLate.resolve({ sessions: [{ kind: "claude", session: "l", title: "Late one" }] });
  await tick();
  assert.doesNotMatch(body.innerHTML, /Late one/);
  P.openProjects();
  assert.match(body.innerHTML, /正在加载会话/);

  // A sidebar request can be in flight when entering the project page.
  P.resetProjects();
  ctx.view = "calico";
  P.loadSessions();
  const side = sLast();
  assert.equal(side.path, "/api/super/project-sessions?sidebar=1");
  ctx.view = "projects";
  P.openProjects();
  assert.equal(side, sLast(), "share the sidebar request while waiting");
  side.resolve({ sessions: [pend], roots: [] });
  await tick();
  assert.equal(U.sessions[0].pane_id, pend.pane_id, "sidebar rows land immediately");
  assert.equal(sLast().path, "/api/super/project-sessions", "the page requests its activity records");
  sLast().resolve({ sessions: [pend], roots: [], recorded: [{ session: "past" }] });
  await tick();
  assert.equal(U.recorded[0].session, "past");
  assert.equal(U.sBusy, false);

  assert.ok([...calls, ...sCalls].every((c) => c.opts.local === true), "every project call stays on this hub");
})().catch((err) => { console.error(err); process.exit(1); });
`
	keyed, err := json.Marshal(projKeyedJS(t))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := runNodeScript(t, "", projMiniDOM+"const KEYED = "+string(keyed)+";\n"+script); err != nil {
		t.Fatalf("projects runtime contracts failed: %v\n%s", err, out)
	}
}
