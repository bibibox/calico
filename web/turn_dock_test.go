package web

import (
	"os"
	"path/filepath"
	"testing"
)

// The end of a personal Claude Code turn: its box sits under the closing reply
// though the call came before it: its recap with the close button beside it, its
// question, replies in order with the agent's pick first, app actions only in a
// live pane's chat. What the work waits on is marked, no heading over it.
// Answered, it folds to its question. An agent's own question looks as ever.
func TestWrapUpBox(t *testing.T) {
	t.Parallel()
	tmpJS := filepath.Join(t.TempDir(), "app.js")
	if err := os.WriteFile(tmpJS, inlinedAppJS(t), 0o600); err != nil {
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
const fns = ["groupThreadMsgs", "endAsks", "isAsyncAsk", "markLiveTail", "hasTurnRealProgress", "renderTurnAsk"];
const c = { esc: (x) => String(x ?? "").replace(/[&<>"']/g, (ch) => "&#" + ch.charCodeAt(0) + ";"), tx: (k, zh) => zh, tlHash32: (s) => String(s).length, actsOf: () => ({}), shownExt: () => null, wrapKeyHint: () => "⌘↵",
  isExplicitTaskBriefText: () => false, isSameBriefText: () => false, parseUserParts: (t) => ({ bodyRaw: t }) };
vm.createContext(c);
vm.runInContext(fns.map(extractFn).join("\n") + "\nglobalThis.T = { " + fns.join(", ") + " };", c);

const user = { kind: "user", turn_id: "t1", text: "go", started_at: 1000 };
const step = { kind: "tool", turn_id: "t1", step_id: "s1", block: "s1", name: "Bash", status: "done", output: "ok", started_at: 2000 };
const box = (more) => ({ kind: "ask", turn_id: "t1", name: "wrap_up", text: "提交吗？", input: "改好了，没提交", options: ["提交"], actions: [{ label: "提交" }, { action: "archive" }, { action: "merge" }], ...more });
const end = { kind: "assistant", turn_id: "t1", text: "都改好了。", phase: "final", started_at: 9000 };
const idle = { isEnded: false, isLiveWorking: false };
const note = { kind: "assistant", turn_id: "t1", text: "先看看", phase: "interim" }, later = { ...step, step_id: "s2", block: "s2" };
const [turn] = c.T.groupThreadMsgs([user, note, step, box({ text: "旧的" }), later, box(), end], idle);
assert.deepEqual([...turn.segments.map((s) => s.kind + (s.steps?.length || ""))], ["interim", "steps2", "reply"], "prose stays where it was said; the box cuts no run and stands apart");
// An older computer keeps a run's notes inside it, a collapsed one's too, once its steps are read: they show the same.
const inner = { ...note, block: "s1" }, work = { kind: "work", turn_id: "t1", step_id: "s1", block: "s1", work: { items: 3 } };
for (const [msgs, opts] of [[[user, step, inner, { ...step, step_id: "s2" }, end], idle], [[user, work, end], { ...idle, workSteps: new Map([["s1", [step, inner, { ...step, step_id: "s2" }]]]) }]]) {
  assert.deepEqual([...c.T.groupThreadMsgs(msgs, opts)[0].segments.map((s) => s.kind + (s.steps?.length || ""))], ["steps1", "interim", "steps1", "reply"]);
}
assert.equal(c.T.groupThreadMsgs([user, work, end], idle)[0].segments[0].lazyWork.block, "s1", "not read yet: one row");
assert.equal(turn.wrap.msg.text, "提交吗？", "the last box of the turn alone");
assert.equal(c.T.hasTurnRealProgress(c.T.groupThreadMsgs([user, box()], idle)), true, "a box is a turn's word too");

const draw = (m, id, live, msgs = [user, m]) => c.T.renderTurnAsk(m, msgs, 1, { id }, live);
let html = draw(box(), "thread", idle);
assert.match(html, /class="ask-card open" data-next="suggest"/);
assert.match(html, /<button[^>]*class="btn small primary" data-act="ask-reply" data-text="提交" data-key="⌘↵" aria-keyshortcuts="[^"]+">/, "the agent's pick first, with its key");
for (const [why, h] of [["an app action first", draw(box({ actions: [{ action: "archive" }, { label: "提交" }] }), "thread", idle)], ["an outside session's", draw(box(), "x-thread", idle)]]) assert.doesNotMatch(h, /data-key/, why);
assert.match(html, /data-act="wrap-app" data-app="archive"/);
assert.doesNotMatch(html, /data-app="merge"/, "no button for what Calico can't do");
assert.match(html, /<span class="opt">merge<\/span>/, "it is only said");
const words = (h) => h.replace(/<[^>]+>/g, "|").replace(/\|+/g, "|");
assert.match(html, /<div class="wrap-top"><div class="recap">改好了，没提交<\/div><button[^>]*data-act="wrap-close"[^>]*>×<\/button><\/div><div class="q">提交吗？<\/div><div class="opts">/, "recap and close button, question, buttons");
assert.equal(words(html), "|改好了，没提交|×|提交吗？|提交|关闭并归档会话|merge|", "no heading, nothing else");
const waits = draw(box({ blocked: true }), "thread", idle);
assert.match(waits, /data-next="blocked" role="group" aria-label="等你回答后才能继续"/);
assert.equal(words(waits), words(html).replace("×|", ""), "it stays till answered: no close button");
assert.match(draw(box({ input: "" }), "thread", idle), /<div class="wrap-top"><div class="q">提交吗？<\/div><button[^>]*>×<\/button><\/div><div class="opts">/, "no recap: beside the question");
assert.doesNotMatch(draw(box(), "x-thread", idle), /wrap-app/, "an outside session's has no action here");
const ended = draw(box(), "thread", { isEnded: true });
assert.doesNotMatch(ended, /<button/, "ended: nothing left to press");
assert.match(ended, /^<div class="ask-card open"[\s\S]*改好了，没提交[\s\S]*提交吗？/);
const answered = draw(box(), "thread", idle, [user, box(), { kind: "user", text: "提交" }]);
assert.match(answered, /^<details class="wrap-done"><summary>提交吗？<svg/, "answered: its question alone, folded");
assert.equal(words(answered), "|提交吗？|改好了，没提交|提交|merge|", "opened, what it said and offered");
assert.doesNotMatch(answered, /<button|ask-card/);
// Its closing message ends on the question: that is where it is asked.
const says = (text, ...more) => { const b = box(); return draw(b, "thread", idle, [user, b, { ...end, text }, ...more]); };
for (const text of ["都改好了。**提交吗？**", "都改好了。\n\n提交吗？\n", "提交吗？"]) {
  assert.equal(words(says(text)), words(html).replace("提交吗？|", ""), text);
  assert.match(says(text), /role="group" aria-label="提交吗？"/);
  assert.equal(says(text, { kind: "user", text: "提交" }), "", "answered: the message has it");
}
for (const text of ["都改好了。", "现在提交吗？", "提交吗？还是先看看。"]) assert.equal(words(says(text)), words(html), text);
assert.match(draw({ kind: "ask", name: "AskUserQuestion", text: "哪个？", options: ["A"] }, "thread", idle), /^<div class="ask-card open"><div class="q"><span class="dot blocked"><\/span>哪个？<\/div>/, "an agent's own question as ever");
`, tmpJS); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}

// What a personal chat's turns show beside their messages: the list of the one
// under way, gone once the turn is over, unless it was cut short or sub-agents
// still run, and standing as an old one when I write into the turn; what still
// runs behind a finished reply; the Hub's proposals, each under the turn it came
// from, answered there once, started as picked or sent to this chat over
// whatever is being written, then a line saying what became of it. The box's app
// actions lead to Calico's own dialogs, one closed stays closed, and its key
// picks the first answer.
func TestTurnDock(t *testing.T) {
	t.Parallel()
	code := cutJS(t, "13-worker-timeline.js", "  function tlIsPlanToolName(", "  function tlActiveLiveHeadline(") +
		projJSCut(t, "12b-agent-chat-stream.js", "  function paneRun(", "") +
		cutJS(t, "18a-worker-drawer-stub.js", "  function parseWorkerTodoMsg(", "  // The worker run live") + projJSCut(t, "12f-turn-dock.js", "  const TURN_PLAN_TOOL", "")
	if out, err := runNodeScript(t, "", `
const assert = require("node:assert/strict"), vm = require("node:vm");
const els = {}, saved = {}, calls = [], sent = [], said = [], did = [];
const el = (id) => (els[id] ||= { id: id.slice(1), hidden: true, on: {}, parts: {}, querySelector(s) { return (this.parts[s] ||= { textContent: "" }); }, addEventListener(t, f) { this.on[t] = f; } });
const row = { cwd: "/w", machine: "", sid: "sA", binding: "b1" }; // one object, rewritten in place as a list does
let answer = async () => ({ ok: true }), live = { isLiveWorking: true }, direct = async () => { throw new Error("not over the composer"); };
const th = el("#thread");
el("#composer")._sendText = (t) => sent.push(t);
const c = { console, threadCache: new Map(), view: "pane", current: "w1:p1", location: { hash: "" }, $: el, esc: String, tx: (k, zh, p) => zh.replace(/\{(\w+)\}/g, (_, n) => p?.[n] ?? ""), curMode: () => "chat",
  find: (id) => Object.assign(row, { pane_id: id }), asSent: (o) => (o ? { ...o } : null), sidOf: (o) => (o.sid ? "k:" + o.sid : ""), newOpId: () => "op", isShell: () => false, isCalicoOwned: () => false, resolveThreadLiveContext: () => live, liveTurnOpen: (l) => !!(l.isLiveWorking || l.isBlocked),
  threadMsgs: (e) => e._msgs, setText: (e, t) => { e.textContent = t; }, curLang: () => "zh", hashField: String, turnMemo: (t) => (t.memo ||= {}), tlHash32: String,
  store: { get: (k, d) => saved[k] ?? d, set: (k, v) => { saved[k] = v; } }, api: (url, o) => { calls.push([url, JSON.parse(JSON.stringify(o.body))]); return answer(); }, paneURL: (id, rest) => id + "/" + rest,
  sendMessageToPane: (...a) => direct(...a), noteLaunch: (r) => "s:" + r.pane_id, paneComposer: { putBack: (key, text) => did.push("draft " + key + "|" + text) }, loadSessions() {}, toast: (m, kind, o) => { said.push(m); c.jump = o?.action; }, closeLiveSession: (o) => did.push("close " + o.pane.pane_id),
  navigator: { platform: "MacIntel" }, document: { addEventListener: (t, f) => { c.key = f; }, querySelector: () => c.dialog }, drawerShell: () => ({ isWorkerOpen: () => false, isAnyRightOpen: () => !!c.drawer }), paneInputEl: () => c.input, input: { value: "" },
  state: { agents: [{ pane_id: "w9:p2", sid: "sN", status: "working" }] }, sidRoute: (o) => (o.sid === "sN" ? "#/p/w9%3Ap2" : ""), effectiveAgentStatus: (v) => v.status, STATUS_LABEL: { working: "工作中" }, sessCardOf: () => ({ ov: c.ov }), blockedWorkerLabel: () => "等你确认", stopKind: () => "", stopKindLabel: () => "",
  projLaunchOpen: () => did.push("new"), ncStart: (...a) => did.push(a.join("|")), ncDraft: () => c.draft, ncComposer: { hasDraft: () => false }, nc: { key: "k" }, draft: {} };
vm.createContext(c);
vm.runInContext(process.argv[1], c);

const plan = (detail) => ({ kind: "tool", name: "mcp__ccd_turn__update_plan", text: "先看一眼", detail });
const user = { kind: "user", text: "go" };
// One turn a message of mine, as drawThread groups them.
const grouped = (msgs) => msgs.reduce((out, msg) => {
  if (msg.kind === "user" || !out.length) out.push({ id: "t" + out.length, user: msg.kind === "user" ? { msg } : null, rawItems: [] });
  if (msg.kind !== "user") out.at(-1).rawItems.push({ msg });
  return out;
}, []);
const cards = (msgs, l) => { live = l; return c.turnCards(th, grouped(msgs), msgs, live); };
// The list on the composer: how it stands, its intro, its steps.
const shown = (msgs, l, held) => {
  th._msgs = msgs;
  th._serverPlan = held;
  const { plan: html, planState } = cards(msgs, l);
  assert.ok(!html || html.startsWith('<section class="turn-plan'));
  return html && [planState, html.match(/<p>(.*?)<\/p>/)?.[1], ...[...html.matchAll(/<li class="is-(\w+)">.*?<span>([^<]*)<\/span>(?:<time.*?<\/time>)?<\/li>/g)].map((m) => m[1] + " " + m[2])];
};
const on = { isLiveWorking: true }, off = { isLiveWorking: false }, wrapped = (name) => ({ kind: "ask", name, text: "提交吗？" });
assert.deepEqual(shown([user, plan("[>] a\n[ ] b"), plan("[x] a\n[>] b\n[ ] c")], on), ["run", "先看一眼", "done a", "active b", "pending c"], "as the last call left it");
assert.deepEqual(shown([user, plan("[x] a\n[x] b")], on), ["done", "先看一眼", "done a", "done b"]);
assert.equal(shown([user, plan("[x] a\n[-] b")], on)[0], "done", "a skipped step is behind it too");
assert.equal(shown([user, plan("[x] a\n[x] b")], off), "", "done and over");
const half = plan("[x] a\n[>] b"), still = ["", "先看一眼", "done a", "active b"], stale = ["stale", ...still.slice(1)];
const words = (phase) => ({ kind: "assistant", text: "还在等", phase }), agent = (status) => ({ kind: "tool", name: "Agent", status, subagent: { background: true } });
assert.deepEqual(shown([user, half], off), still, "stopped half way: off the composer");
assert.equal(shown([user, half], { isFailed: true })[0], "fail", "unless an error stopped it");
assert.deepEqual(shown([user, half, words()], off), still, "cut short in its words too");
for (const by of ["", " for tool use"]) {
  const cut = { kind: "user", text: "[Request interrupted by user" + by + "]" };
  assert.deepEqual(shown([user, half, cut], off), still, "interrupted" + by);
  assert.equal(shown([user, half, cut, user], off), "", "till my next message");
}
assert.deepEqual(shown([user, half], { isBlocked: true }), ["ask", ...still.slice(1)], "it waits for my leave");
assert.match(cards([user, half], { isBlocked: true }).plan, /b<\/span><time class="plan-say">等你确认<\/time>/);
const shell = { kind: "tool", name: "Bash", status: "done", output: "Command running in background with ID: b1" };
assert.equal(shown([user, half, shell, words("final")], off), "", "the turn over, a background command or not");
assert.equal(shown([user, half, shell, words("final")], on), "", "nor back while my next message is on its way");
assert.deepEqual(shown([user, half, shell, words("final"), shell], on), ["run", ...still.slice(1)], "back as the turn is woken and works on");
assert.equal(shown([user, half, words("final"), { kind: "compaction" }], off), "");
assert.deepEqual(shown([user, half, agent("running"), words("final")], off), still, "sub-agents it waits for");
assert.equal(shown([user, half, agent("done"), words("final")], off), "");
for (const name of ["wrap_up", "recap"]) {
  const done = [user, plan("[x] a\n[x] b"), wrapped(name)];
  assert.deepEqual([shown(done, on), shown([...done, words("final")], on)], [["done", "先看一眼", "done a", "done b"], ""], name + ": all checked off till the closing message is in");
  assert.deepEqual(shown([user, plan("[x] a"), wrapped(name), plan("[>] c")], on), ["run", "先看一眼", "active c"], "a new list after it");
}
// A message of mine into the turn: the list stands as an old one while the work goes on, till the next.
const old = (...msgs) => { const was = shown(msgs, on); return was && [was, cards(msgs, on).plan.includes("你上一条消息之前的计划")]; };
assert.deepEqual(old(user, half, user), [stale, true]);
assert.deepEqual(old(user, half, user, shell, user), [stale, true], "more of them");
assert.deepEqual(old(user, half, user, plan("[>] c")), [["run", "先看一眼", "active c"], false], "the next list");
assert.equal(shown([user, half, user], off), "", "at rest");
assert.equal(old(user, plan("[x] a"), user), "", "nothing left on it");
for (const over of [words("final"), { ...words(), err_kind: "api" }]) assert.equal(old(user, half, over, user), "", "the turn was over");
// Once the plan closes, all background agents remain reachable from the reply, counted once.
row.background = true;
c.ov = { commands: [{ status: "running" }, { status: "done" }], subagents: [{ status: "running" }, { status: "running" }] };
const behind = (msgs, l) => { th._msgs = msgs; const x = cards(msgs, l); return [x.running.replace(/<[^>]*>/g, ""), x.plan.match(/data-running>([^<]*)/)?.[1]]; };
assert.deepEqual(behind([user, words("final")], off), ["1 个后台命令运行中 · 2 个子 agent 运行中", undefined]);
assert.deepEqual(behind([user, half, agent("running"), agent("running"), words("final")], off), ["1 个后台命令运行中 · 2 个子 agent 运行中", undefined]);
assert.deepEqual(behind([user, half, agent("running"), words("final")], off), ["1 个后台命令运行中 · 2 个子 agent 运行中", undefined], "one of an earlier turn's too");
assert.deepEqual(behind([user, half, agent("running")], on), ["", undefined], "at work: its steps say so");
c.ov = { subagents: [{ status: "running" }] };
assert.deepEqual(behind([user, half, agent("running"), agent("running"), words("final")], off), ["2 个子 agent 运行中", undefined], "the chat can lead its overview, even with no commands");
const sig = th._cardsSig;
row.background = false;
assert.ok(c.cardsSig(th) !== sig, "drawn again as that ends");
assert.deepEqual(behind([user, words("final")], off), ["", undefined], "its terminal tells of none");
c.ov = null;
assert.deepEqual(shown([{ kind: "tool", name: "Bash" }], on, { ...plan("[>] a"), turn_id: "t1" }), ["run", "先看一眼", "active a"], "a turn longer than the messages here");
assert.equal(shown([{ kind: "tool", name: "Bash" }], on, plan("[>] a")), "", "a list of an older turn");
const long = [{ kind: "tool", name: "Bash", turn_id: "t1" }, { kind: "user", text: "[Request interrupted by user]", turn_id: "t2" }];
assert.deepEqual(shown(long, off, { ...half, turn_id: "t1" }), still, "a long turn interrupted");
assert.equal(shown(long, off, { ...half, turn_id: "t0" }), "", "not an older turn's");
for (const name of ["update_plan", "update_steps", "todo_write", "TodoWrite"]) {
  const native = { ...plan("[>] a"), name };
  assert.deepEqual(shown([user, native], on), ["run", undefined, "active a"], name + ": a native list too, without Claude's intro");
  assert.equal(shown([user, native, user], on), "", name + ": never a previous turn's list");
  assert.equal(shown([{...native, turn_id:"t1"}, {...shell, turn_id:"t2"}], on), "", name + ": the new user line missing too");
  assert.equal(shown([user, { ...native, error: true }], on), "", name + ": a refused call");
}
const tool = (args) => ({ kind: "tool", name: "update_plan", input: JSON.stringify(args) });
assert.deepEqual(shown([user, tool({ plan: [{ step: "a", status: "in_progress" }] })], on), ["run", undefined, "active a"]);
assert.deepEqual(shown([user, tool({ todos: [{ content: "b", status: "completed" }] })], on), ["done", undefined, "done b"]);
assert.equal(shown([user, plan("[>] a")], { isEnded: true }), "");
th._msgs = null;
assert.equal(cards([user, plan("[>] a")], on).plan, "", "messages not known to be of this run");

(async () => {
  const card = (id, more) => ({ id, title: "修测试 " + id, prompt: "修 parser_test", background: "背景", context: "fresh", state: "open", ...more });
  // Whose turn each comes under: that of the call whose result names it, wherever the chat went since; else the one
  // under way when it was made; else the last. The log's word places a card and never makes one.
  const at = (s) => new Date(s * 1000).toISOString(), ask = (s) => ({ ...user, started_at: s * 1000 });
  const call = (id, more) => ({ kind: "tool", name: "mcp__ccd_session__start_session", output: "Proposed as a card; task_id: " + id + ". Nothing runs until the user starts it.", ...more });
  const under = (msgs, ...cards) => {
    th._tasks = { run: c.paneRun(c.current), list: cards };
    return [...c.turnCards(th, grouped(msgs), msgs, off).tasks].map(([turn, html]) => turn.id + ":" + [...html.matchAll(/data-task="(\w+)"/g)].map((m) => m[1]));
  };
  const chat = [ask(10), call("task_a"), ask(20), { kind: "tool", name: "Bash", output: "task_id: task_b" }, call("task_a", { error: true }), ask(30)];
  assert.deepEqual(under(chat, card("task_a", { at: at(99) })), ["t0:task_a"], "its own call, not one refused for it");
  assert.deepEqual(under(chat, card("task_b", { at: at(12) }), card("task_c", { at: at(25) }), card("task_d", { at: at(26) })), ["t0:task_b", "t1:task_c,task_d"], "its call not here: when it was made");
  assert.deepEqual(under(chat, card("task_e", { at: at(5) }), card("task_f")), ["t2:task_e,task_f"], "from before these messages: still in sight");
  assert.deepEqual(under(chat, ...["started", "unsent", "here", "dismissed"].map((state) => card("task_g", { at: at(5), state }))), [], "but not what became of one");
  assert.deepEqual(under(chat), [], "none but the Hub's");

  // The chat drawn again as drawThread does; tasks: what of them shows.
  const tasks = { innerHTML: "" };
  th._msgs = [ask(10)];
  th._redraw = () => { tasks.innerHTML = [...c.turnCards(th, grouped(th._msgs), th._msgs, live).tasks.values()].join(""); };
  const list = (...cards) => {
    live = off;
    th._chatView = { run: c.paneRun(c.current) };
    th._tasks = { run: th._chatView.run, list: cards.map((x) => ({ at: at(99), ...x })) };
    c.redrawTasks();
  };
  const press = (id, act) => c.answerTask(id, act);
  list(card("a"), card("b"), card("d", { state: "starting" }));
  assert.equal(tasks.innerHTML.match(/<section /g).length, 3);
  assert.equal(tasks.innerHTML.match(/data-task-act="start" disabled/g).length, 1, "one on its way takes no answer");
  // Started as picked, once.
  const start = { textContent: "" };
  const pick = (id, way) => {
    const picked = { dataset: { task: id }, querySelector: () => start };
    th.on.change({ target: { value: way, matches: () => true, closest: () => picked } });
    return picked.dataset.sig;
  };
  const sigOf = (id) => c.taskSig(th._tasks.list.find((x) => x.id === id));
  pick("a", "fork");
  assert.equal(start.textContent, "开启新会话");
  let go;
  answer = () => new Promise((ok) => { go = ok; });
  const first = press("a", "start");
  await press("a", "start");
  go({ pane_id: "w9:p2", sid: "sN" });
  await first;
  assert.deepEqual(calls.splice(0), [["w1:p1/tasks/a", { action: "start", context: "fork" }]], "a second press asks nothing");
  const line = (id) => tasks.innerHTML.match(new RegExp('<section class="task-row"[^>]*data-task="' + id + '".*?</section>'))?.[0].replace(/^<section[^>]*>|<\/section>$/g, "");
  assert.equal(line("a"), '<a href="#/p/w9%3Ap2">修测试 a</a><small><span class="dot working" aria-hidden="true"></span>工作中</small>', "the way to it, and how it stands");
  assert.ok(said.pop().includes("修测试 a"));
  c.state.agents = [];
  assert.ok(th._cardsSig !== c.cardsSig(th), "drawn again as that moves");
  // Here: into this chat, past the draft. Gone meanwhile: the card goes, nothing sent.
  answer = async () => ({ ok: true });
  await press("b", "here");
  assert.deepEqual([calls.splice(0), sent.splice(0)], [[["w1:p1/tasks/b", { action: "here", context: "" }]], ["在这里处理这个任务：修测试 b\n\n修 parser_test"]]);
  assert.equal(line("b"), "<span>修测试 b</span><small>转到这里处理</small>");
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
  const drawnAs = sigOf("g"), nowAs = pick("g", "edit");
  assert.equal(start.textContent, "去编辑", "the button says it leads to a draft");
  assert.ok(nowAs !== drawnAs && nowAs === sigOf("g"), "changed in place: a redraw finds it as it is, and keeps the picker and an open brief");
  c.redrawTasks();
  assert.match(tasks.innerHTML, /data-task="g"[\s\S]*data-task-act="start">去编辑</);
  await press("g", "start");
  assert.deepEqual([calls.splice(0), did.splice(0), c.draft.cwd], [[["w1:p1/tasks/g", { action: "edit", context: "" }]], ["|claude||修测试 g\n\n修 parser_test\n\n背景"], "/w"]);
  // Up, its brief not in: that waits in the new session's composer, one click away, and nothing says it runs.
  list(card("a"), card("g"), card("h"));
  assert.ok(tasks.innerHTML.match(/value="fresh" selected/g).length === 3 && !tasks.innerHTML.includes("去编辑"), "a pick goes with its card");
  said.length = 0;
  answer = async () => ({ pane_id: "w9:p1", sent: false, warning: "停在对话框上", draft: "修测试 h\n\n修 parser_test" });
  await press("h", "start");
  assert.deepEqual([calls.splice(0), did.splice(0)], [[["w1:p1/tasks/h", { action: "start", context: "fresh" }]], ["draft s:w9:p1|修测试 h\n\n修 parser_test"]]);
  assert.equal(line("h"), "<span>修测试 h</span><small>已打开，说明未自动发出</small>", "never started twice");
  assert.deepEqual(said.splice(0), ["停在对话框上", "新会话已打开，任务还没发出，说明在它的输入框里：修测试 h"]);
  c.jump.run();
  assert.equal(c.location.hash, "#/p/w9%3Ap1");
  c.redrawTasks();
  assert.notEqual(tasks.innerHTML, "");
  c.current = "w2:p1";
  c.redrawTasks();
  assert.equal(tasks.innerHTML, "", "another pane's own only");
  c.current = "w1:p1";
  // A click on a card in the chat answers it.
  const pressed = { dataset: { taskAct: "dismiss" }, closest: (s) => (s === ".thread" ? th : s === "[data-task]" ? { dataset: { task: "a" } } : pressed) };
  answer = async () => ({ ok: true });
  th._chatView.run = null;
  th.on.click({ target: pressed });
  assert.equal(calls.length, 0, "no answer before the chat's first patch");
  row.binding = "b2";
  th._chatView.run = c.paneRun(c.current);
  th.on.click({ target: pressed });
  c.redrawTasks();
  assert.deepEqual([calls.length, tasks.innerHTML], [0, ""], "new run on the same pane gets neither old tasks nor clicks");
  row.binding = "b1";
  th._chatView.run = c.paneRun(c.current);
  c.redrawTasks();
  th.on.click({ target: pressed });
  await new Promise((r) => setImmediate(r));
  assert.deepEqual([calls.splice(0), line("a")], [[["w1:p1/tasks/a", { action: "dismiss", context: "" }]], "<span>修测试 a</span><small>已忽略</small>"]);
  // One of the last turn's that waits for me is told, for its box to step aside; one answered, or an earlier turn's, is not.
  const waits = (msgs, ...list) => { th._tasks = { run: th._chatView.run, list }; return c.turnCards(th, grouped(msgs), msgs, off).asks; };
  assert.deepEqual([waits([ask(10), call("task_a")], card("task_a")), waits([ask(10), call("task_a")], card("task_a", { state: "dismissed" })), waits([ask(10), call("task_a"), ask(20)], card("task_a")), waits([ask(10)], card("task_a", { at: at(5) }))], [true, false, false, false]);

  // The box's key: from the chat or the empty composer alone.
  const main = { getClientRects: () => (main.off ? [] : [1]), click: () => did.push("first") }, form = el("#composer");
  els["#thread .ask-card .btn[data-key]"] = main;
  form.contains = (t) => t === form;
  const page = { closest: () => null }, elsewhere = { closest: () => ({}) }, beside = { closest: () => null };
  const body = c.document.body = { closest: () => null };
  th.closest = () => null;
  el("#detail").contains = (t) => t !== beside && t !== body;
  const key = (target, more) => { let took = false; c.key({ key: "Enter", metaKey: true, target, preventDefault() { took = true; }, stopPropagation() {}, ...more }); return [took, did.splice(0).length]; };
  assert.deepEqual([key(page), key(form), key(form, { metaKey: false, ctrlKey: true })], [[true, 1], [true, 1], [true, 1]]);
  assert.deepEqual(key(body), [true, 1], "a card just answered had the focus");
  c.drawer = true;
  assert.deepEqual([key(body), key(page)], [[false, 0], [true, 1]], "the page's may be the drawer's");
  c.drawer = false;
  assert.deepEqual([key(elsewhere), key(beside), key(page, { metaKey: false }), key(page, { repeat: true }), key(page, { shiftKey: true })], Array(5).fill([false, 0]));
  for (const [name, set] of Object.entries({ draft: (x) => { c.input.value = x ? "写到一半" : ""; }, files: (x) => { form._files = x ? [{}] : []; }, notes: (x) => { form._notes = () => x ? [{}] : []; }, dialog: (x) => { c.dialog = x || null; }, hidden: (x) => { main.off = x; }, sent: (x) => { main.disabled = x; }, page: (x) => { c.view = x ? "calico" : "pane"; } })) {
    set(true);
    assert.deepEqual(key(page), [false, 0], name);
    set(false);
  }
  assert.deepEqual(key(page), [true, 1]);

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
  assert.equal(c.wrapClosed({ ...m, blocked: true }), false, "one the work waits on is never away");
})().catch((e) => { console.error(e); process.exit(1); });
`, code); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
