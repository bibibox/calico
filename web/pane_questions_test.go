package web

import (
	"os"
	"path/filepath"
	"testing"
)

// A Codex session's open questions show in the pane composer, right above its
// input box: options to pick and change, a written answer for anything else,
// kept by each question's own index, and only the submit button sends, once
// every question has an answer and never twice. A terminal dialog comes first.
func TestPaneQuestionCard(t *testing.T) {
	t.Parallel()
	tmpJS := filepath.Join(t.TempDir(), "app.js")
	if err := os.WriteFile(tmpJS, inlinedAppJS(t), 0o600); err != nil {
		t.Fatal(err)
	}
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
const src = fs.readFileSync(process.argv[1], "utf8");
const html = fs.readFileSync("index.html", "utf8");
const i18n = fs.readFileSync("i18n.js", "utf8");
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

const submitBtn = { disabled: true };
const box = { hidden: true, innerHTML: "", querySelectorAll: () => [], querySelector: (q) => (q === "[data-q-submit]" ? submitBtn : null) };
const calls = [];
let reply = null;
const ctx = vm.createContext({
  view: "pane", current: "w1:p1", state: { agents: [] }, lastLive: null, qPicks: new Map(), qSends: new Map(), Q_HOLD_MS: 120000,  $: (q) => (q === "#q-card" ? box : null),
  find: (id) => ctx.state.agents.find((a) => a.pane_id === id),
  actsOf: (o) => o?.actions || {},
  curLang: () => "zh",
  esc: (x) => String(x ?? "").replace(/[&<>"']/g, (c) => "&#" + c.charCodeAt(0) + ";"),
  tx: (k, fb, p) => fb.replace(/\{(\w+)\}/g, (_, n) => p?.[n] ?? ""),
  paneURL: (id, rest) => "/api/panes/" + encodeURIComponent(id) + "/" + rest,
  api: (url, opts) => { calls.push([url, JSON.parse(JSON.stringify(opts.body))]); return reply(); },
});
const fns = ["liveDialogShown", "paneQuestionGroup", "paneQuestionAnswers", "paneQuestionsReady", "renderPaneQuestions", "submitPaneQuestions", "pickPaneQuestion", "writePaneQuestion"];
vm.runInContext(fns.map(extractFn).join("\n") + "\n;globalThis.__t = { " + fns.join(", ") + " };", ctx);
const T = ctx.__t;
const show = (v) => { ctx.state.agents = [v]; T.renderPaneQuestions(v); return T.paneQuestionGroup(v); };
const submitDisabled = () => /data-q-submit disabled/.test(box.innerHTML);

(async () => {
  // Only where the pane's actions say its questions are answered here (a local personal Codex).
  const answer = { answer: true };
  const qA = [{ call: "call_A", index: 0, title: "删掉旧分支？", options: ["允许", "保留"] }];
  assert.equal(show({ pane_id: "w1:p1", questions: qA, actions: { read: true, send: "prompt" } }), null);
  assert.equal(box.hidden, true, "no card where the actions say no answer");

  // One question: picking selects and can change, nothing goes until the submit button.
  const one = { pane_id: "w1:p1", questions: qA, actions: answer };
  let g = show(one);
  assert.equal(box.hidden, false);
  assert.match(box.innerHTML, /删掉旧分支？/);
  assert.match(box.innerHTML, /data-q-opt="-1"[^>]*>其他…</);
  assert.ok(submitDisabled(), "nothing picked: no submit");
  T.pickPaneQuestion(g, 0, 1);
  T.pickPaneQuestion(g, 0, 0);
  assert.equal(calls.length, 0, "a pick sends nothing");
  assert.match(box.innerHTML, /data-q-opt="0" aria-pressed="true"/);
  assert.match(box.innerHTML, /data-q-opt="1" aria-pressed="false"/);
  assert.ok(!submitDisabled());
  let release;
  reply = () => new Promise((r) => { release = r; });
  const sending = T.submitPaneQuestions(g);
  assert.deepEqual(calls, [["/api/panes/w1%3Ap1/questions", { call: "call_A", answers: [{ index: 0, answer: "允许" }] }]]);
  assert.match(box.innerHTML, /发送中…/);
  assert.ok(submitDisabled());
  T.submitPaneQuestions(g);
  assert.equal(calls.length, 1, "never sent twice");
  release({ ok: false, code: "unconfirmed", error: "回答已输入终端，Codex 还没记录它" });
  await sending;
  assert.match(box.innerHTML, /Codex 还没记录它/);
  assert.ok(submitDisabled(), "held until Codex records it or the hold runs out");
  T.renderPaneQuestions({ pane_id: "w1:p1" });
  assert.equal(box.hidden, true, "answered anywhere: the card goes");

  // Several questions, kept by their own index: one answered elsewhere leaves the
  // other's written answer where it was. A failure shows and can be tried again.
  const multi = { pane_id: "w1:p1", actions: answer, questions: [
    { call: "call_B", index: 0, title: "Q1", options: ["a", "b"] },
    { call: "call_B", index: 1, title: "Q2" },
    { call: "call_C", index: 0, title: "Q3" },
  ] };
  g = show(multi);
  assert.match(box.innerHTML, /2 个问题/);
  assert.match(box.innerHTML, /之后还有 1 组/);
  assert.match(box.innerHTML, /class="q-other" data-q="1"/, "no options: written in");
  assert.doesNotMatch(box.innerHTML, /Q3/, "one call at a time");
  T.pickPaneQuestion(g, 0, 0);
  assert.ok(submitDisabled(), "Q2 still unanswered");
  T.writePaneQuestion(g, 1, " 自己写的 ");
  assert.equal(submitBtn.disabled, false, "typing enables the submit button in place");
  T.writePaneQuestion(g, 1, " ");
  assert.equal(submitBtn.disabled, true);
  T.writePaneQuestion(g, 1, " 自己写的 ");
  g = show({ pane_id: "w1:p1", actions: answer, questions: multi.questions.slice(1) });
  assert.ok(!submitDisabled());
  reply = () => Promise.reject(Object.assign(new Error("终端输入框里有还没发送的文字"), { code: "input_pending" }));
  await T.submitPaneQuestions(g);
  assert.deepEqual(calls[1], ["/api/panes/w1%3Ap1/questions", { call: "call_B", answers: [{ index: 1, answer: "自己写的" }] }]);
  assert.match(box.innerHTML, /q-status is-err[^>]*>终端输入框里有还没发送的文字/);
  assert.doesNotMatch(box.innerHTML, /disabled/, "a failure can be tried again");

  // A terminal dialog in the chat comes first; the card is back once it's gone.
  ctx.lastLive = { status: "blocked", asking: true, approval: { id: "d1" } };
  T.renderPaneQuestions(ctx.state.agents[0]);
  assert.equal(box.hidden, true);
  ctx.lastLive = { status: "blocked", asking: false };
  T.renderPaneQuestions(ctx.state.agents[0]);
  assert.equal(box.hidden, false);

  // Editing this pane's open question in the global queue updates its composer
  // too. A new showing of the same call gets none of that draft or its submit.
  const mainInput = {}, queueSubmit = {};
  box.querySelector = (q) => q === "[data-q-submit]" ? submitBtn : mainInput;
  const queue = { hidden: true, querySelectorAll: () => [], querySelector: () => queueSubmit };
  const v = ctx.state.agents[0];
  T.renderPaneQuestions(v, queue);
  T.writePaneQuestion(g, 1, "从全局待处理填写", queue);
  assert.equal(mainInput.value, "从全局待处理填写");
  assert.equal(queueSubmit.disabled, false);
  box.querySelector = () => null; // the composer was cleared during a switch
  T.writePaneQuestion(g, 1, "继续编辑", queue);
  assert.equal(T.paneQuestionAnswers(g)[0].answer, "继续编辑");
  v.questions = [{ ...v.questions[0], interaction: { id: "replacement" } }];
  await T.submitPaneQuestions(g);
  assert.equal(calls.length, 2, "an old queue submit sends nothing");
  T.renderPaneQuestions(v, queue);
  assert.match(queue.innerHTML, /data-q-submit disabled/);

  // In the composer right above its input box, so as wide; Enter in a written
  // answer only stops the form's own submit; drawn with the header and the live card.
  assert.match(html, /<form class="composer" id="composer">\s*<div class="q-card" id="q-card"[^>]*hidden><\/div>\s*<section class="plan" id="d-plan"[^]*?<\/section>\s*<div class="cbox">/);
  assert.match(src, /e\.key === "Enter" && !e\.isComposing && e\.target\.closest\("\.q-other"\)\) e\.preventDefault\(\);/);
  assert.match(extractFn("renderHead"), /renderPaneQuestions\(v\);/);
  assert.match(extractFn("drawLive"), /lastLive = l;\s*renderPaneQuestions\(find\(current\)\);/);
  // A live card's choices and keys follow whether its pane (the drawer: its run) takes answers, on every refresh.
  const syncAskActs = new Function("return " + extractFn("syncAskActs"))();
  const keys = [{ disabled: false }, { disabled: false }], card = { querySelectorAll: (s) => (s === ".ask .pq-opt" ? keys : []) };
  syncAskActs(card, false);
  assert.deepEqual(keys.map((k) => k.disabled), [true, true]);
  syncAskActs(card, true);
  assert.deepEqual(keys.map((k) => k.disabled), [false, false]);
  assert.match(extractFn("redrawOnLiveChange"), /syncAskActs\(\$\("#live"\), !!actsOf\(find\(current\)\)\.approve\)/);
  assert.match(extractFn("syncWorkerComposerUI"), /syncAskActs\(wdLiveEl, !!a\.approve\)/);
  assert.match(src, /data-raw[^\n]*drawLive\(lastLive\); return; \}\n\s*if \(!actsOf\(find\(current\)\)\.approve\) return;/);
  assert.match(src, /data-raw[^\n]*drawWdLive\(wdLastLive\); return; \}\n\s*if \(!wdActs\(\)\.approve\) return;/);
  for (const k of ["detail.qTitle", "detail.qOther", "detail.qSubmit", "detail.qMore", "detail.qSent"]) {
    assert.equal(i18n.split('"' + k + '":').length - 1, 2, k + " in zh and en");
  }
})().catch((e) => { console.error(e); process.exit(1); });
`
	if out, err := runNodeScript(t, ".", script, tmpJS); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
