package web

import "testing"

// The end-of-turn box's commit asks the session in a message, shown in full
// first and always the same words, past the draft, and only in the run and box
// it was asked for. History, an answered box, a worker's and an outside
// session's just say it, as they do an action only the Claude app has, whose
// place no other button takes.
func TestWrapCommit(t *testing.T) {
	t.Parallel()
	code := cutJS(t, "13-worker-timeline.js", "  function renderTurnAsk(", "  // Pane chat (#thread) time") +
		projJSCut(t, "12f-turn-dock.js", "  // The end-of-turn boxes I closed", "")
	if out, err := runNodeScript(t, "", `
const assert = require("node:assert/strict"), vm = require("node:vm");
const panes = {}, asked = [], sent = [], said = [], composer = { _sendText: (t) => sent.push(t) };
let live, reply;
const c = { find: (id) => panes[id], asSent: (o) => (o ? { ...o } : null), title: (v) => "修解析器 " + v.pane_id, esc: (x) => String(x ?? "").replace(/[&<>"']/g, (ch) => "&#" + ch.charCodeAt(0) + ";"),
  tx: (k, zh, p) => zh.replace(/\{(\w+)\}/g, (_, n) => p?.[n] ?? ""), actsOf: () => ({}), shownExt: () => null, tlHash32: String, $: (q) => (q === "#composer" ? composer : null),
  resolveThreadLiveContext: () => live, threadMsgs: (e) => e._msgs, store: { get: (k, d) => d, set() {} }, toast: (m) => said.push(m),
  closeLiveSession: () => said.push("close"), projLaunchOpen: () => said.push("new"), askUser: (q) => { asked.push(q); return reply(); } };
vm.createContext(c);
vm.runInContext(process.argv[1], c);

const user = { kind: "user", text: "go" };
const box = (...actions) => ({ kind: "ask", name: "wrap_up", turn_id: "t1", started_at: 5, text: "提交吗？", actions });
const commit = box({ action: "commit", label: "rm -rf /" }, { label: "先不用" });
const draw = (m, id = "thread", ctx = { isEnded: false }, later = []) => c.renderTurnAsk(m, [user, m, ...later], 1, { id }, ctx);
let html = draw(commit);
assert.match(html, /class="btn small primary" data-act="wrap-app" data-app="commit">提交改动</);
assert.match(html, /class="btn small" data-act="ask-reply" data-text="先不用"/);
assert.doesNotMatch(html, /rm -rf/, "none of the log's words on it");
for (const [why, old] of Object.entries({ history: draw(commit, "thread", { isEnded: true }), answered: draw(commit, "thread", undefined, [user]), outside: draw(commit, "x-thread"), worker: draw(commit, "wd-thread") })) {
  assert.doesNotMatch(old, /wrap-app/, why);
  assert.match(old, /<span class="opt">提交改动<\/span>/, why);
}
html = draw(box({ action: "create_pr" }, { label: "先不用" }));
assert.match(html, /<span class="opt">create pr<\/span>/);
assert.doesNotMatch(html, /primary/, "the second pick stays the second");
html = draw(box({ action: "constructor", label: "<b>" }));
assert.match(html, /<span class="opt">&#60;b&#62;<\/span>/);
assert.doesNotMatch(html, /wrap-app/);

const th = {};
const open = () => {
  Object.assign(th, { id: "thread", _msgs: [user, commit], _tlTurns: [{ id: "t1", wrap: { msg: commit, index: 1 } }] });
  Object.assign(c, { view: "pane", current: "w1:p1" });
  Object.assign(panes, { "w1:p1": { pane_id: "w1:p1", sid: "s1", binding: "b1" }, "w2:p1": { pane_id: "w2:p1", binding: "b9" } });
  live = { isEnded: false };
  composer.hidden = false;
  asked.length = sent.length = said.length = 0;
};
const press = async () => {
  const buttons = [{}, {}];
  c.onWrapAct({ dataset: { act: "wrap-app", app: "commit" }, closest: (s) => (s === ".thread" ? th : s === ".turn" ? { dataset: { turnId: "t1" } } : { querySelectorAll: () => buttons }) });
  await new Promise((r) => setImmediate(r));
  return buttons.every((x) => x.disabled);
};
const ended = () => { live = { isEnded: true }; }, answered = () => { th._msgs = [...th._msgs, user]; };
(async () => {
  open();
  let decide;
  reply = () => new Promise((r) => { decide = r; });
  await press();
  assert.deepEqual([asked.length, sent.length], [1, 0], "nothing goes before my word");
  assert.equal(asked[0].title, "把这条消息发给「修解析器 w1:p1」？");
  decide(true);
  await new Promise((r) => setImmediate(r));
  assert.deepEqual(sent, ["仅提交本次任务的改动，不要推送。"]);
  assert.deepEqual([...asked[0].text], sent, "what was shown is what is sent");

  open();
  reply = async () => true;
  assert.equal(await press(), true, "one answer");
  open();
  reply = async () => false;
  assert.equal(await press(), false);
  assert.deepEqual([asked.length, sent.length, said.length], [1, 0, 0], "a no");

  for (const [why, change] of Object.entries({
    "another session": () => { c.current = "w2:p1"; }, "another page": () => { c.view = "calico"; }, "another run": () => { panes["w1:p1"] = { pane_id: "w1:p1", sid: "s1", binding: "b2" }; },
    "another run, its row rewritten in place": () => { panes["w1:p1"].binding = "b2"; }, "another conversation in place": () => { panes["w1:p1"].sid = "s2"; }, "a pane gone": () => { delete panes["w1:p1"]; },
    "another box": () => { th._tlTurns = [{ id: "t1", wrap: { msg: { ...commit, started_at: 6 }, index: 1 } }]; }, "no composer": () => { composer.hidden = true; }, ended, answered,
  })) {
    open();
    reply = async () => { change(); return true; };
    await press();
    assert.deepEqual([asked.length, [...sent], [...said]], [1, [], ["会话已经变了，这条消息没有发送"]], why + " by the time I answered");
  }
  reply = async () => true;
  for (const [why, change] of Object.entries({ ended, answered, outside: () => { th.id = "x-thread"; } })) {
    open();
    change();
    await press();
    assert.deepEqual([asked.length, sent.length], [0, 0], why + ": asks nothing");
  }
})().catch((e) => { console.error(e); process.exit(1); });
`, code); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
