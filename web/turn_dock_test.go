package web

import (
	"os"
	"path/filepath"
	"testing"
)

// The end of a personal Claude Code turn: its box sits under the closing reply
// though the call came before it, replies in order with the agent's pick first,
// app actions only in a live pane's chat, what the work waits on apart from a
// next step.
func TestWrapUpBox(t *testing.T) {
	t.Parallel()
	tmpJS := filepath.Join(t.TempDir(), "app.js")
	if err := os.WriteFile(tmpJS, AppJS(), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runNodeScript(t, ".", `
const assert = require("node:assert/strict"), fs = require("node:fs"), vm = require("node:vm");
const src = fs.readFileSync(process.argv[1], "utf8");
function extractFn(name) {
  const idx = src.indexOf("function " + name + "(");
  assert.ok(idx >= 0, "missing " + name);
  let b = 0, i = src.indexOf("(", idx), p = 0;
  for (; i < src.length; i++) { if (src[i] === "(") p++; else if (src[i] === ")" && --p === 0) break; }
  for (i = src.indexOf("{", i); i < src.length; i++) {
    if (src[i] === "{") b++;
    else if (src[i] === "}" && --b === 0) return src.slice(idx, i + 1);
  }
  throw new Error("unterminated " + name);
}
const fns = ["groupThreadMsgs", "markLiveTail", "placeTurnProse", "foldWorkedRun", "inlineRunNotes", "hasTurnRealProgress", "renderTurnAsk"];
const c = { esc: (x) => String(x ?? "").replace(/[&<>"']/g, (ch) => "&#" + ch.charCodeAt(0) + ";"), tx: (k, zh) => zh, tlHash32: (s) => String(s).length, actsOf: () => ({}), shownExt: () => null,
  isExplicitTaskBriefText: () => false, isSameBriefText: () => false, parseUserParts: (t) => ({ bodyRaw: t }) };
vm.createContext(c);
vm.runInContext(fns.map(extractFn).join("\n") + "\nglobalThis.T = { " + fns.join(", ") + " };", c);

const user = { kind: "user", turn_id: "t1", text: "go", started_at: 1000 };
const step = { kind: "tool", turn_id: "t1", step_id: "s1", block: "s1", name: "Bash", status: "done", output: "ok", started_at: 2000 };
const box = (more) => ({ kind: "ask", turn_id: "t1", name: "wrap_up", text: "提交吗？", input: "改好了，没提交", options: ["提交"], actions: [{ label: "提交" }, { action: "archive" }, { action: "merge" }], ...more });
const end = { kind: "assistant", turn_id: "t1", text: "都改好了。", phase: "final", started_at: 9000 };
const idle = { isEnded: false, isLiveWorking: false };
const [turn] = c.T.groupThreadMsgs([user, step, box({ text: "旧的" }), box(), end], { ...idle, selfChat: true });
assert.deepEqual([...turn.segments.map((s) => s.kind + (s.worked ? ":worked" : ""))], ["steps:worked", "reply"], "the reply folds its work, the box stands apart");
assert.equal(turn.wrap.msg.text, "提交吗？", "the last box of the turn alone");
assert.equal(c.T.hasTurnRealProgress(c.T.groupThreadMsgs([user, box()], idle)), true, "a box is a turn's word too");

const draw = (m, id, live, msgs = [user, m]) => c.T.renderTurnAsk(m, msgs, 1, { id }, live);
let html = draw(box(), "thread", idle);
assert.match(html, /class="ask-card open" data-next="suggest"/);
assert.match(html, /<button[^>]*class="btn small primary" data-act="ask-reply" data-text="提交">/, "the agent's pick first");
assert.match(html, /data-act="wrap-app" data-app="archive"/);
assert.doesNotMatch(html, /data-app="merge"/, "no button for what Calico can't do");
assert.match(html, /<span class="opt">merge<\/span>/, "it is only said");
assert.match(html, /data-act="wrap-close"/);
assert.match(draw(box({ blocked: true }), "thread", idle), /data-next="blocked"[\s\S]*等你回答后才能继续/);
assert.doesNotMatch(draw(box(), "x-thread", idle), /wrap-app/, "an outside session's has no action here");
for (const [why, old] of [["ended", draw(box(), "thread", { isEnded: true })], ["answered", draw(box(), "thread", idle, [user, box(), { kind: "user", text: "提交" }])]]) {
  assert.doesNotMatch(old, /<button/, why + ": nothing left to press");
  assert.match(old, /提交吗？/);
}
assert.equal(draw({ kind: "ask", name: "recap", input: "都好了" }, "thread", idle), '<div class="recap-note">都好了</div>', "a recap alone asks nothing");
`, tmpJS); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

// Above the composer: the list of the turn under way, gone with a new message
// or once it is done and over; the Hub's proposals, each answered there once,
// started as picked or sent to this chat over whatever is being written. The
// box's app actions lead to Calico's own dialogs, and one closed stays closed.
func TestTurnDock(t *testing.T) {
	t.Parallel()
	code := cutJS(t, "13-worker-timeline.js", "  function tlIsPlanToolName(", "  function tlActiveLiveHeadline(") +
		cutJS(t, "18-worker-drawer.js", "  function parseWorkerTodoMsg(", "  function extractWorkerTodos(") + projJSCut(t, "12f-turn-dock.js", "  const TURN_PLAN_TOOL", "")
	if out, err := runNodeScript(t, "", `
const assert = require("node:assert/strict"), vm = require("node:vm");
const els = {}, saved = {}, calls = [], sent = [], said = [], did = [];
const el = (id) => (els[id] ||= { id: id.slice(1), hidden: true, on: {}, parts: {}, querySelector(s) { return (this.parts[s] ||= { textContent: "" }); }, addEventListener(t, f) { this.on[t] = f; } });
const row = { cwd: "/w", machine: "", sid: "sA", binding: "b1" }; // one object, rewritten in place as a list does
let answer = async () => ({ ok: true }), live = { isLiveWorking: true }, direct = async () => { throw new Error("not over the composer"); };
const th = el("#thread");
el("#composer")._sendText = (t) => sent.push(t);
const c = { console, view: "pane", current: "w1:p1", location: { hash: "" }, $: el, esc: String, tx: (k, zh, p) => zh.replace(/\{(\w+)\}/g, (_, n) => p?.[n] ?? ""), curMode: () => "chat",
  find: (id) => Object.assign(row, { pane_id: id }), asSent: (o) => (o ? { ...o } : null), sidOf: (o) => (o.sid ? "k:" + o.sid : ""), newOpId: () => "op", isShell: () => false, isCalicoOwned: () => false, resolveThreadLiveContext: () => live, liveTurnOpen: (l) => !!l.isLiveWorking,
  threadMsgs: (e) => e._msgs, setText: (e, t) => { e.textContent = t; }, paintTodos: (t, going) => { c.painted = [t.done, t.total, going]; }, tlHash32: String,
  store: { get: (k, d) => saved[k] ?? d, set: (k, v) => { saved[k] = v; } }, api: (url, o) => { calls.push([url, JSON.parse(JSON.stringify(o.body))]); return answer(); }, paneURL: (id, rest) => id + "/" + rest,
  sendMessageToPane: (...a) => direct(...a), noteLaunch: (r) => "s:" + r.pane_id, paneComposer: { putBack: (key, text) => did.push("draft " + key + "|" + text) }, loadSessions() {}, toast: (m, kind, o) => { said.push(m); c.jump = o?.action; }, closeLiveSession: (o) => did.push("close " + o.pane.pane_id),
  projLaunchOpen: () => did.push("new"), ncStart: (...a) => did.push(a.join("|")), ncDraft: () => c.draft, ncComposer: { hasDraft: () => false }, nc: { key: "k" }, draft: {} };
vm.createContext(c);
vm.runInContext(process.argv[1], c);

const plan = (detail) => ({ kind: "tool", name: "mcp__ccd_turn__update_plan", text: "先看一眼", detail });
const user = { kind: "user", text: "go" }, box = el("#turn-plan");
const shown = (msgs, l, held) => { th._msgs = msgs; th._serverPlan = held; live = l; c.painted = null; c.drawTurnDock(); return [!box.hidden, c.painted && [...c.painted]]; };
const on = { isLiveWorking: true }, off = { isLiveWorking: false };
assert.deepEqual(shown([user, plan("[>] a\n[ ] b"), plan("[x] a\n[>] b")], on), [true, [1, 2, true]], "as the last call left it");
assert.equal(box.parts[".turn-plan-intro"].textContent, "先看一眼");
assert.deepEqual(shown([user, plan("[x] a\n[x] b")], on), [true, [2, 2, true]]);
assert.deepEqual(shown([user, plan("[x] a\n[x] b")], off), [false, null], "done and over");
assert.deepEqual(shown([user, plan("[>] a\n[ ] b"), user], on), [false, null], "a new message leaves the old list");
assert.deepEqual(shown([{ kind: "tool", name: "Bash" }], on, { ...plan("[>] a"), turn_id: "t1" }), [true, [0, 1, true]], "a turn longer than the messages here");
assert.deepEqual(shown([{ kind: "tool", name: "Bash" }], on, plan("[>] a")), [false, null], "a list of an older turn");
assert.deepEqual(shown([user, plan("[>] a")], { isEnded: true }), [false, null]);

(async () => {
  const card = (id, more) => ({ id, title: "修测试 " + id, prompt: "修 parser_test", background: "背景", context: "fresh", state: "open", ...more });
  const list = (...cards) => { live = off; th._tasks = { pane: "w1:p1", list: cards }; c.drawTurnDock(); return el("#turn-tasks"); };
  const press = (id, act) => c.answerTask(id, act);
  const tasks = list(card("a"), card("b"), card("d", { state: "starting" }));
  assert.equal(tasks.hidden, false);
  assert.equal(tasks.innerHTML.match(/data-task-act="start" disabled/g).length, 1, "one on its way takes no answer");
  // Started as picked, once.
  const start = { textContent: "" };
  const pick = (id, way) => tasks.on.change({ target: { value: way, matches: () => true, closest: () => ({ dataset: { task: id }, querySelector: () => start }) } });
  pick("a", "fork");
  assert.equal(start.textContent, "开启新会话");
  let go;
  answer = () => new Promise((ok) => { go = ok; });
  const first = press("a", "start");
  await press("a", "start");
  go({ pane_id: "w9:p1" });
  await first;
  assert.deepEqual(calls.splice(0), [["w1:p1/tasks/a", { action: "start", context: "fork" }]], "a second press asks nothing");
  assert.ok(!tasks.innerHTML.includes('data-task="a"') && said.pop().includes("修测试 a"));
  // Here: into this chat, past the draft. Gone meanwhile: the card goes, nothing sent.
  answer = async () => ({ ok: true });
  await press("b", "here");
  assert.deepEqual([calls.splice(0), sent.splice(0)], [[["w1:p1/tasks/b", { action: "here", context: "" }]], ["在这里处理这个任务：修测试 b\n\n修 parser_test"]]);
  // The pane went on, or I left it, before the answer came: the words go to the run I clicked in alone. Refused there,
  // they wait in its own draft; never in the composer, another conversation's now.
  const words = "在这里处理这个任务：修测试 m\n\n修 parser_test", kept = ["draft k:sA|" + words], to = [];
  const other = () => Object.assign(row, { sid: "sB", binding: "b2" }), gone = "会话已经变了，这条消息没有发送";
  for (const [why, change, refused, drafts, hub] of [
    ["another session", other, "", []],
    ["another session, refused", other, "rejected", kept],
    ["another session, nobody can tell", other, "unknown", []],
    ["another run of it", () => { row.binding = "b2"; }, "rejected", kept],
    ["another not told yet", () => { row.sid = row.binding = undefined; }, "rejected", kept],
    ["another page", () => { c.view = "calico"; }, "", []],
    ["a linked Hub's, on another session", other, "", kept, "mac"],
  ]) {
    Object.assign(row, { sid: "sA", binding: "b1", hub });
    c.view = "pane";
    calls.length = said.length = did.length = 0;
    list(card("m"));
    answer = async () => { change(); return { ok: true }; };
    direct = async (pane, text, here, v) => {
      to.push([pane, text, here(), v.sid, v.binding]);
      if (refused) throw Object.assign(new Error(gone), { delivery: refused });
    };
    await press("m", "here");
    assert.deepEqual([calls.length, sent.length, to.splice(0)], [1, 0, hub ? [] : [["w1:p1", words, false, "sA", "b1"]]], why);
    assert.deepEqual([did.splice(0), said.splice(0)], [drafts, refused || hub ? [gone] : []], why);
  }
  Object.assign(row, { sid: "sA", binding: "b1", hub: undefined });
  c.view = "pane";
  direct = async () => { throw new Error("not over the composer"); };
  list(card("e"), card("f"), card("g"));
  answer = async () => { throw Object.assign(new Error("过期了"), { code: "task_gone" }); };
  await press("e", "here");
  assert.ok(!tasks.innerHTML.includes('data-task="e"') && !sent.length && said.pop() === "过期了");
  answer = async () => { throw new Error("没启动"); };
  await press("f", "start");
  assert.match(tasks.innerHTML, /data-task="f"[\s\S]*data-task-act="start">/, "one that did not start can be tried again");
  // To edit first: a draft on the new-session page, in this folder; nothing starts.
  calls.length = 0;
  answer = async () => ({ ok: true });
  const drawnAs = tasks.innerHTML;
  pick("g", "edit");
  assert.equal(start.textContent, "去编辑", "the button says it leads to a draft");
  c.drawTurnDock();
  assert.equal(tasks.innerHTML, drawnAs, "changed in place: a redraw keeps the picker and an open brief");
  assert.match(tasks._html, /data-task="g"[\s\S]*data-task-act="start">去编辑</);
  await press("g", "start");
  assert.deepEqual([calls.splice(0), did.splice(0), c.draft.cwd], [[["w1:p1/tasks/g", { action: "edit", context: "" }]], ["|claude||修测试 g\n\n修 parser_test\n\n背景"], "/w"]);
  // Up, its brief not in: that waits in the new session's composer, one click away, and nothing says it runs.
  list(card("a"), card("g"), card("h"));
  assert.ok(tasks.innerHTML.match(/value="fresh" selected/g).length === 3 && !tasks.innerHTML.includes("去编辑"), "a pick goes with its card");
  said.length = 0;
  answer = async () => ({ pane_id: "w9:p1", sent: false, warning: "停在对话框上", draft: "修测试 h\n\n修 parser_test" });
  await press("h", "start");
  assert.deepEqual([calls.splice(0), did.splice(0)], [[["w1:p1/tasks/h", { action: "start", context: "fresh" }]], ["draft s:w9:p1|修测试 h\n\n修 parser_test"]]);
  assert.ok(!tasks.innerHTML.includes('data-task="h"'), "never started twice");
  assert.deepEqual(said.splice(0), ["停在对话框上", "新会话已打开，任务还没发出，说明在它的输入框里：修测试 h"]);
  c.jump.run();
  assert.equal(c.location.hash, "#/p/w9%3Ap1");
  c.current = "w2:p1";
  c.drawTurnDock();
  assert.equal(tasks.hidden, true, "another pane's own only");
  c.current = "w1:p1";

  // The box's own buttons.
  const m = { turn_id: "t1", started_at: 5, text: "归档吗？" };
  th._tlTurns = [{ id: "t1", wrap: { msg: m } }];
  let drawn = 0;
  th._redraw = () => drawn++;
  const btn = (dataset) => ({ dataset, closest: (s) => (s === ".thread" ? th : s === ".turn" ? { dataset: { turnId: "t1" } } : null) });
  c.onWrapAct(btn({ act: "wrap-app", app: "archive" }));
  c.onWrapAct(btn({ act: "wrap-app", app: "new_session" }));
  c.onWrapAct(btn({ act: "wrap-app", app: "merge" }));
  assert.deepEqual(did.splice(0), ["close w1:p1", "new"], "each through Calico's own dialog");
  live = { isEnded: true };
  c.onWrapAct(btn({ act: "wrap-app", app: "archive" }));
  assert.deepEqual(did, [], "an ended one does nothing");
  assert.equal(c.wrapClosed(m), false);
  c.onWrapAct(btn({ act: "wrap-close" }));
  assert.deepEqual([c.wrapClosed(m), c.wrapClosed({ ...m, started_at: 6 }), drawn], [true, false, 1], "closed, and it alone");
})().catch((e) => { console.error(e); process.exit(1); });
`, code); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
