package web

import (
	"os"
	"path/filepath"
	"testing"
)

// A card answers only the showing it is drawn for: a pane's next question
// alike starts clean, a queued dialog follows a newer showing of the same
// dialog, and an end-of-turn question in history only shows.
func TestInteractionCards(t *testing.T) {
	t.Parallel()
	tmpJS := filepath.Join(t.TempDir(), "app.js")
	if err := os.WriteFile(tmpJS, AppJS(), 0o600); err != nil {
		t.Fatal(err)
	}
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
const src = fs.readFileSync(process.argv[1], "utf8");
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
const load = (ctx, fns) => {
  vm.createContext(ctx);
  vm.runInContext(fns.map(extractFn).join("\n") + "\n;globalThis.__t = { " + fns.join(", ") + " };", ctx);
  return ctx.__t;
};
const esc = (x) => String(x ?? "").replace(/[&<>"']/g, (c) => "&#" + c.charCodeAt(0) + ";");
const tx = (k, fb, p) => fb.replace(/\{(\w+)\}/g, (_, n) => p?.[n] ?? "");

(async () => {
  // 1. A pane's question card keeps picks by showing (by run where a node has none).
  const box = { hidden: true, innerHTML: "", querySelectorAll: () => [], querySelector: () => null };
  const sent = [];
  const qc = {
    view: "pane", current: "w1:p1", state: { agents: [] }, lastLive: null, qPicks: new Map(), qSends: new Map(), Q_HOLD_MS: 120000,
    $: (q) => (q === "#q-card" ? box : null), find: (id) => qc.state.agents.find((a) => a.pane_id === id), actsOf: (o) => o?.actions || {},
    curLang: () => "zh", esc, tx, paneURL: (id, rest) => id + "/" + rest, api: (url, opts) => { sent.push(JSON.parse(JSON.stringify(opts.body))); return Promise.resolve({ ok: true }); },
  };
  const Q = load(qc, ["liveDialogShown", "paneQuestionGroup", "paneQuestionAnswers", "paneQuestionsReady", "renderPaneQuestions", "submitPaneQuestions", "pickPaneQuestion", "shownPaneQuestionGroup"]);
  const pane = (binding, it) => ({ pane_id: "w1:p1", binding, actions: { answer: true },
    questions: [{ call: "call_1", index: 0, title: "删掉旧分支？", options: ["允许", "保留"], ...(it && { interaction: { id: it, binding } }) }] });
  const show = (v) => { qc.state.agents = [v]; Q.renderPaneQuestions(v); };
  const picked = () => /aria-pressed="true"/.test(box.innerHTML);

  show(pane("b1", "i1"));
  Q.pickPaneQuestion(Q.shownPaneQuestionGroup(), 0, 1);
  assert.ok(picked());
  // A dialog over the same showing steps the card aside; back, its pick is too.
  qc.lastLive = { status: "blocked", approval: { id: "d1" } };
  show(pane("b1", "i1"));
  assert.equal(box.hidden, true);
  qc.lastLive = null;
  show(pane("b1", "i1"));
  assert.ok(picked(), "the pick is back with the card");
  // The pane rebound, its next question under the same call id: the card still shows i1 when a click comes.
  qc.state.agents = [pane("b2", "i2")];
  assert.equal(Q.shownPaneQuestionGroup(), null, "a card drawn for another showing answers nothing");
  assert.ok(!picked(), "drawn again for i2, i1's pick left behind");
  assert.deepEqual([...qc.qPicks.keys()], []);
  const g = Q.shownPaneQuestionGroup();
  Q.pickPaneQuestion(g, 0, 0);
  await Q.submitPaneQuestions(g);
  assert.deepEqual(sent, [{ call: "call_1", interaction: "i2", answers: [{ index: 0, answer: "允许" }] }]);
  // A node without showings: its run tells one question from the next.
  show(pane("b3"));
  Q.pickPaneQuestion(Q.shownPaneQuestionGroup(), 0, 1);
  show(pane("b3"));
  assert.ok(picked(), "the same run keeps it");
  show(pane("b4"));
  assert.ok(!picked(), "another run starts clean");

  // 2. An open end-of-turn question answers only on a live run: history (#/h/..., read as finished), an ended one shows it.
  const tc = { esc, tx, actsOf: (o) => o?.actions || {}, shownExt: () => null, loginAuthHintHTML: () => "" };
  const R = load(tc, ["resolveThreadLiveContext", "idleLiveCtx", "endedLiveCtx", "renderTurnAsk"]);
  const wrap = { kind: "ask", name: "wrap_up", text: "要收尾吗？", options: ["继续", "收尾"] };
  // The chat's tail as its owner set it (openHist: a finished read; openExt: a live outside session).
  const ask = (live) => { const el = { id: "x-thread", _live: live }; return R.renderTurnAsk(wrap, [wrap], 0, el, R.resolveThreadLiveContext(el)); };
  let html = ask(R.endedLiveCtx);
  assert.doesNotMatch(html, /data-act="ask-reply"/, "history answers nothing");
  assert.equal(html.match(/<span class="opt">/g)?.length, 2, "its question and options still show");
  assert.match(html, /要收尾吗？/);
  assert.equal(ask(() => R.idleLiveCtx(false)).match(/data-act="ask-reply"/g)?.length, 2, "a live Claude app session still answers");
  assert.doesNotMatch(ask(() => R.idleLiveCtx(true)), /data-act="ask-reply"/, "nor one no longer live");
  assert.doesNotMatch(R.renderTurnAsk(wrap, [wrap], 0, { id: "wd-thread" }, { isEnded: true }), /data-act="ask-reply"/, "nor an ended worker");

  // 3. The queued dialog follows the live card to a newer showing of the same dialog.
  let updates = 0;
  const sc = { state: { todo: [{ kind: "ask", pane_id: "p1", ask: { id: "d1", interaction: { id: "i1" } } }] }, _liveAsks: { ref: null, map: new Map() },
    dismissBlockedToast() {}, scheduleLiveUpdates: () => updates++, LIVE_SIDE: 1, LIVE_HEAD: 2, LIVE_SUPER: 4, superBodyKey: "", view: "pane",
    renderPendingBar() {}, syncNavPendingBadge() {} };
  const S = load(sc, ["askShowing", "sameDialog", "syncSuperAskFromLive"]);
  const live = (it) => ({ status: "blocked", asking: true, approval: { id: "d1", ...(it && { interaction: { id: it } }) } });
  const over = () => (sc._liveAsks.ref === sc.state.todo ? sc._liveAsks.map.get("p1") : undefined);
  S.syncSuperAskFromLive("p1", "", live("i1"));
  assert.equal(over(), undefined, "the showing the queue has");
  S.syncSuperAskFromLive("p1", "", live("i2"));
  assert.equal(S.askShowing(over()), "i2", "a newer showing of the same dialog is not the old one");
  S.syncSuperAskFromLive("p1", "", live("i2"));
  assert.equal(updates, 1, "the same showing again changes nothing");
  S.syncSuperAskFromLive("p1", "", live("i3"));
  assert.equal(S.askShowing(over()), "i3");
  assert.equal(updates, 2);
  S.syncSuperAskFromLive("p1", "", live());
  assert.equal(over(), undefined, "an older node's card, without showings: its dialog id alone, the queued one");

  // 4. A clicked live card patched in place keeps busy for the same request, drops it for another.
  const { patchAskCardInPlace } = load({}, ["patchAskCardInPlace", "setAskFold"]);
  const card = (id, it) => { const a = { "data-ask-id": id, "data-ask-interaction": it };
    return { dataset: {}, style: {}, getAttribute: (k) => a[k] ?? null, setAttribute: (k, v) => { a[k] = v; }, querySelector: () => null }; };
  const busyAfter = (from, to) => { const c = card(...from); c.dataset.busy = "1"; c.style.opacity = ".5";
    patchAskCardInPlace(c, card(...to)); return [c.dataset.busy, c.style.opacity]; };
  assert.deepEqual(busyAfter(["d1", "i1"], ["d1", "i1"]), ["1", ".5"], "the same showing stays busy");
  assert.deepEqual(busyAfter(["d1", "i1"], ["d1", "i2"]), [undefined, ""], "a new showing of the same dialog is clickable");
  assert.deepEqual(busyAfter(["d1", ""], ["d1", ""]), ["1", ".5"], "no showings, the same fingerprint stays busy");
  assert.deepEqual(busyAfter(["d1", ""], ["d2", ""]), [undefined, ""], "no showings, another fingerprint is clickable");

  // 5. A live card's Enter answers like Esc, by its dialog and showing. A paired remote's card (its id only) takes
  // the Hub's showing of that pane and dialog as it first shows, and keeps it while it stays up.
  const asked = [], typed = [];
  const lc = { state: { todo: [{ kind: "ask", pane_id: "p2", ask: { id: "d1", interaction: { id: "i9" } } },
    { kind: "ask", pane_id: "p1", ask: { id: "d1", interaction: { id: "i1" } } }] },
    find: () => ({ actions: { approve: true } }), actsOf: (o) => o?.actions || {}, tx, toast() {},
    api: (url, opts) => { asked.push(JSON.parse(JSON.stringify(opts.body))); return Promise.resolve({}); } };
  const L = load(lc, ["askShowing", "sameDialog", "answerAsk", "answerShownAsk", "answerLiveKey", "liveCardAsk"]);
  const type = (kind, body) => typed.push(...body.keys);
  await L.answerLiveKey("p1", "enter", type, "d1", "i1");
  L.answerLiveKey("p1", "down", type, "d1", "i1");
  L.answerLiveKey("p1", "enter", type, "", "");
  assert.deepEqual(asked, [{ pane: "p1", id: "d1", interaction: "i1", key: "enter" }]);
  assert.deepEqual(typed, ["down", "enter"], "arrows, and an older node's card, type");
  const shows = (l, prev) => L.askShowing(L.liveCardAsk("p1", l, prev));
  const l1 = { approval: { id: "d1" } };
  assert.equal(shows(l1), "i1", "this pane's queued dialog alike");
  lc.state.todo = [{ kind: "ask", pane_id: "p1", ask: { id: "d1", interaction: { id: "i2" } } }]; // a newer menu alike
  const l2 = { approval: { id: "d1" } };
  assert.equal(shows(l2, l1), "i1", "the card up keeps its own");
  assert.equal(shows(l2), "i1", "drawn again from a cache too");
  assert.equal(shows({ approval: { id: "d1" } }, { status: "working" }), "i2", "shown anew: the queue then");
  assert.equal(shows({ approval: { id: "d1", interaction: { id: "i7" } } }, l1), "i7", "its own showing stays");
  const l3 = { approval: { id: "d3" } };
  assert.equal(shows(l3), "", "none alike: its id alone");
  lc.state.todo = [{ kind: "ask", pane_id: "p1", ask: { id: "d3", interaction: { id: "i3" } } }];
  assert.equal(shows({ approval: { id: "d3" } }, l3), "", "nor one queued after it showed");
  assert.deepEqual(lc.state.todo[0].ask, { id: "d3", interaction: { id: "i3" } }, "the queue untouched");

  // 6. The global queue follows the exact showing in a different pane, even when
  // it also has native questions. A concurrent click and a rebound send nothing.
  const qPane = { ...pane("run", "call"), pane_id: "q" };
  const worker = { ...pane("runW", "callW"), pane_id: "w", actions: { approve: true } };
  const dialog = { id: "d", interaction: { id: "i", binding: "runW" }, choices: [{ act: "allow" }] };
  const entry = { id: "ask:w", kind: "ask", pane_id: "w", ask: dialog };
  let finish;
  const gc = {
    ...qc, view: "projects", current: null, state: { agents: [worker, qPane] }, find: (p) => gc.state.agents.find((v) => v.pane_id === p),
    activeTodo: () => [entry], todoAskPanes: () => new Set(["w"]), todoAsks: () => ({ asks: [entry] }),
    readDialog: (q) => ({q, blocks:[]}), askBodyHTML: () => "",
    api(url, opts) { assert.equal(opts.local, true); asked.push(JSON.parse(JSON.stringify(opts.body))); return new Promise((r) => { finish = r; }); },
    setTimeout() {}, toast() {}, ASK_STATE_SAID: {}, askSending: new Map(), ASK_SEND_HOLD_MS: 4000,
  };
  const G = load(gc, ["globalPendingItems", "globalPendingKey", "canAnswerGlobal", "pendingKindOf", "paneQuestionGroup",
    "askShowing", "answerAsk", "answerPendingAsk", "askAnswerError", "bareId", "rowHub",
    "globalPendingContent", "globalPendingRow", "globalPendingExpansion", "askOptsHTML", "stripThreadMarkdownLine"]);
  const rows = G.globalPendingItems();
  assert.equal(rows.length, 2);
  assert.equal(rows[1].g.pane, "q");
  assert.ok(G.canAnswerGlobal(rows[0]) && G.canAnswerGlobal(rows[1]));
  const old = G.globalPendingKey(rows[0]);
  worker.binding = "new";
  assert.notEqual(G.globalPendingKey(rows[0]), old);
  assert.equal(G.canAnswerGlobal(rows[0]), false);
  worker.binding = "runW";
  worker.actions.approve = false;
  assert.equal(G.canAnswerGlobal(rows[0]), false);
  worker.actions.approve = true;
  dialog.interaction.id = "next";
  await G.answerPendingAsk("w", 0, "", "d", "i");
  const first = G.answerPendingAsk("w", 0, "", "d", "next");
  await G.answerPendingAsk("w", 0, "", "d", "next");
  finish({});
  await first;
  assert.deepEqual(asked.slice(1), [{ pane: "w", choice: 0, id: "d", interaction: "next" }]);

  // A plain confirmation (no call or choices) takes keys only. Only the
  // Hub's explicit freeform flag permits a written answer.
  entry.ask = { id: "simple", question: "继续？" };
  const confirmation = G.globalPendingContent(rows[0]);
  assert.match(confirmation, /data-k="enter"/);
  assert.match(confirmation, /data-k="esc"/);
  assert.doesNotMatch(confirmation, /data-gp-send/);
  gc.api = async (url, opts) => { asked.push(JSON.parse(JSON.stringify(opts.body))); };
  await G.answerPendingAsk("w", null, "", "simple", "", "typed");
  assert.equal(asked.length, 2);
  entry.ask.freeform = true;
  const writable = G.globalPendingContent(rows[0]);
  assert.match(writable, /data-gp-send/);
  assert.doesNotMatch(writable, /data-k="enter"/);
  await G.answerPendingAsk("w", null, "", "simple", "", "typed");
  assert.deepEqual(asked[2], {pane:"w", id:"simple", text:"typed"});

  const previous = [{key:"a"}, {key:"b"}, {key:"c"}];
  assert.equal(G.globalPendingExpansion("b", previous, ["a", "b", "c"]), "b");
  for (const keys of [["b","c"], ["x","a","b","c"], ["b","a","c"], ["a","b"]]) {
    assert.equal(G.globalPendingExpansion("b", previous, keys), "", "moving controls requires a new click");
  }
  const missing = G.globalPendingRow({ ...rows[0], v:null, pane:"w@other" }, "gone", false);
  assert.match(missing.html, /w@other/);
  assert.doesNotMatch(missing.html, /Calico|本机/);

  // A long report stays out of the decision card. The Hub options are
  // visible before chat history loads, but only the matching entry can send.
  const opt = { kind:"opt", p:{ id:"report", summary:"计划已整理好", options:["A & B", "暂缓"] } };
  let report;
  gc.findChatEntryById = () => report;
  gc.busyReplyOpts = new Set();
  const unloaded = G.globalPendingContent(opt);
  assert.match(unloaded, /value="A &#38; B" disabled/);
  assert.match(unloaded, /请前往原会话处理/);
  assert.doesNotMatch(unloaded, /发送答复/);
  report = { role:"calico", options:opt.p.options, text:"### 方案\n" + "长报告\n".repeat(500) + "**清理哪些集群？**" };
  const decision = G.globalPendingContent(opt);
  assert.match(decision, />清理哪些集群？</);
  assert.match(decision, /暂缓.*查看上下文.*disabled>发送答复/s);
  assert.doesNotMatch(decision, /长报告|###|\*\*|data-opt=/);
  report.text = "复杂报告";
  opt.p.summary = "~~~metrics\n结果|3|完成\n~~~";
  opt.p.topic = "清理计划";
  assert.match(G.globalPendingContent(opt), />清理计划</);
  opt.p.summary = "| 集群 | 计划 |";
  assert.match(G.globalPendingContent(opt), />清理计划</);
  for (const summary of ["选 A|B 还是 C|D？", "ps | grep job | wc -l || exit 1"]) {
    opt.p.summary = summary;
    assert.ok(G.globalPendingContent(opt).includes(">" + summary + "</div>"));
  }
  for (const summary of ["~~~metrics\n结果|3|完成\n~~~", "| 集群 | 计划 |", "--- | :---:", "**"]) {
    const check = { kind:"check", p:{ id:"report", summary } };
    assert.match(G.globalPendingContent(check), />有一项等你确认<.*查看上下文.*标为已处理/);
  }
  report.options = ["已变更"];
  assert.doesNotMatch(G.globalPendingContent(opt), /发送答复/);

  gc.hubs = [{ key: "linked" }];
  worker.hub = "linked";
  worker.pane_id = "w!linked";
  gc.api = async (url, opts) => {
    assert.equal(opts.peer.key, "linked");
    assert.equal(opts.body.pane, "w");
    assert.equal(opts.body.text, "!linked !other", "answer text is not a routing hint");
  };
  await G.answerAsk("w!linked", dialog, { text: "!linked !other" });
  gc.hubs = [];
  await assert.rejects(G.answerAsk("w!linked", dialog, { text: "!other" }));
})().catch((e) => { console.error(e); process.exit(1); });
`
	if out, err := runNodeScript(t, ".", script, tmpJS); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
