package web

import (
	"strings"
	"testing"
)

// A session's title is edited in its details: from the title its agent keeps, sent as the live or the ended
// session's rename, and left as it was by an unchanged or a refused one.
func TestSessionTitleEdit(t *testing.T) {
	t.Parallel()
	script := projMiniDOM + sessionRenameStubs + projJSCut(t, "12h-session-head.js", "  function editSessionTitle(", "\n  for (const prefix of") + sessionRenameChecks
	out, err := runNodeScriptOutput(t, "", script)
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("session title edit: %v\n%s", err, out)
	}
}

const sessionRenameStubs = `
const assert = require("node:assert/strict"), document = dom.document;
Object.defineProperty(Object.getPrototypeOf(dom.el("<i></i>")), "className", { get() { return this.getAttribute("class") || ""; }, set(v) { this.setAttribute("class", v); } });
Object.assign(Object.getPrototypeOf(dom.el("<i></i>")), { select() { this.focus(); }, remove() { this.parentNode?.removeChild(this); }, after(n) { this.parentNode.insertBefore(n, this.nextElementSibling); } });
const root = dom.root(), calls = [], toasts = [];
root.innerHTML = ["d", "x"].map((p) => '<div id="' + p + '-info"><header class="session-pop-title"><strong></strong><button id="' + p + '-rename"></button></header><div></div></div><button id="' + p + '-env"></button>').join("");
const $ = (s) => root.querySelector(s), esc = (s) => String(s).replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;");
const tx = (k, zh, vars = {}) => zh.replace(/\{(\w+)\}/g, (_, n) => vars[n]), toast = (m, kind) => toasts.push([m, kind || ""]);
const cleanLabel = (s) => (typeof s === "string" ? s.replace(/\s+/g, " ").trim() : "");
const paneCmd = (v) => "pane " + v.pane_id, histCmd = (h) => "hist " + h.id;
const refreshLocalList = (f) => calls.push(["list", f]), loadSessions = () => calls.push(["rows"]);
let fail = null;
const sessionCommand = async (...a) => { calls.push(a); if (fail) throw fail; };
for (const p of ["d", "x"]) $("#" + p + "-info").hidePopover = function () { this.fire("toggle", { newState: "closed" }); this.ls.toggle = []; };
`

const sessionRenameChecks = `
const open = (p, row) => {
  $("#" + p + "-env")._row = row;
  editSessionTitle(p);
  const form = $("#" + p + "-info form"), [input, save, cancel, error] = form.children, ev = { preventDefault() {} };
  return { form, input, save, cancel, error, head: $("#" + p + "-info .session-pop-title"),
    submit: async (v) => { if (v !== undefined) input.value = v; form.fire("submit", ev); await new Promise((r) => setImmediate(r)); },
    esc: (o) => form.fire("keydown", { key: "Escape", ...ev, ...o }) };
};
(async () => {
  let e = open("d", { pane_id: "w1:p1", topic: '查 "登录" <失败>' });
  assert.deepEqual([e.input.value, e.head.hidden, document.activeElement === e.input], ['查 "登录" <失败>', true, true]);
  await e.submit(' 查 "登录"  <失败> ');
  assert.deepEqual([calls.length, toasts.length, e.form.isConnected, e.head.hidden], [0, 0, false, false], "unchanged: nothing sent");

  e = open("d", { pane_id: "w1:p1" });
  assert.equal(e.input.value, "", "untitled: not the words shown in its place");
  fail = new Error("终端停在一个对话框上");
  await e.submit("排查登录");
  assert.deepEqual([e.error.textContent, e.save.disabled, e.form.isConnected, toasts.length], ["终端停在一个对话框上", false, true, 0], "refused: still there to try again");
  fail = null;
  await e.submit("  排查   登录 ");
  assert.deepEqual(calls.splice(0), [["pane w1:p1", "rename", { title: "排查登录" }], ["pane w1:p1", "rename", { title: "排查 登录" }]]);
  assert.deepEqual([toasts.splice(0), e.form.isConnected, e.head.hidden], [[["已改名为「排查 登录」", ""]], false, false]);

  e = open("x", { id: "h1", title: "旧名字" });
  e.esc({ isComposing: true });
  assert.ok(e.form.isConnected, "the input method's own Esc");
  e.esc({});
  assert.deepEqual([e.form.isConnected, e.head.hidden, document.activeElement.id], [false, false, "x-rename"]);
  e = open("x", { id: "h1", title: "旧名字" });
  await e.submit("新名字");
  assert.deepEqual(calls.splice(0), [["hist h1", "rename-history", { title: "新名字" }], ["list", "hist"], ["rows"]]);

  // Its details closed, or on another session, before the answer: told all the same.
  e = open("d", { pane_id: "w1:p1", topic: "a" });
  fail = new Error("没能确认");
  e.input.value = "b";
  e.form.fire("submit", { preventDefault() {} });
  $("#d-info").hidePopover();
  await new Promise((r) => setImmediate(r));
  assert.deepEqual([toasts.splice(0).pop(), e.head.hidden], [["没能确认", "error"], false]);
  console.log("ok");
})().catch((err) => { console.log(err); process.exitCode = 1; });
`
