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
    readDialog: (q, call) => ({q, blocks:[call?.note]}), askBodyHTML: (blocks) => blocks.join(""),
    api(url, opts) { assert.equal(opts.local, true); asked.push(JSON.parse(JSON.stringify(opts.body))); return new Promise((r) => { finish = r; }); },
    setTimeout() {}, toast() {}, ASK_STATE_SAID: {}, askSending: new Map(), ASK_SEND_HOLD_MS: 4000,
  };
  const G = load(gc, ["globalPendingItems", "globalPendingKey", "canAnswerGlobal", "pendingKindOf", "paneQuestionGroup",
    "paneQuestionAnswers", "paneQuestionsReady", "renderPaneQuestions", "submitPaneQuestions", "pickPaneQuestion",
    "askShowing", "askQueueNote", "answerAsk", "answerPendingAsk", "askAnswerError", "bareId", "rowHub",
    "globalPendingContent", "globalPendingChoice", "globalPendingHeader", "globalPendingIndex", "globalPendingPick",
    "globalPendingShortcut", "isIMEComposing", "isEditableActiveElement",
    "bindGlobalPending", "hasExternalApprovalContext", "hasExplicitExternalApproval", "askOptsHTML", "stripThreadMarkdownLine"]);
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
  const confirmation = G.globalPendingContent(G.globalPendingItems()[0]);
  assert.match(confirmation, /data-k="enter"/);
  assert.match(confirmation, /data-k="esc"/);
  assert.doesNotMatch(confirmation, /data-gp-send|gp-confirm/);
  gc.api = async (url, opts) => { asked.push(JSON.parse(JSON.stringify(opts.body))); };
  await G.answerPendingAsk("w", null, "", "simple", "", "typed");
  assert.equal(asked.length, 2);
  entry.ask.freeform = true;
  const writable = G.globalPendingContent(G.globalPendingItems()[0]);
  assert.match(writable, /data-gp-send/);
  assert.doesNotMatch(writable, /data-k="enter"/);
  await G.answerPendingAsk("w", null, "", "simple", "", "typed");
  assert.deepEqual(asked[2], {pane:"w", id:"simple", text:"typed"});

  const keys = ["a", "b", "c"];
  assert.equal(G.globalPendingIndex(keys, "a", 0, -1), 2);
  assert.equal(G.globalPendingIndex(keys, "c", 2, 1), 0);
  assert.equal(G.globalPendingIndex(["x", ...keys], "b", 1, 0), 2, "retain the request when new items arrive");
  assert.equal(G.globalPendingIndex(["a", "c"], "b", 1, 0), 1, "advance to the successor");
  assert.equal(G.globalPendingIndex(["a", "b"], "c", 2, 0), 1, "fall back to the previous page");
  assert.equal(G.globalPendingIndex([], "c", 2, 0), -1);
  // While typing an answer, a remote resolution must not hand subsequent
  // digits to a different session, even after the double-click interval.
  const draft = {tagName:"INPUT", dataset:{q:"0"}, selectionStart:1, selectionEnd:3, selectionDirection:"forward"};
  const modal = {open:true, contains:el => el === draft, close(){ this.open = false; }};
  const redraw = {
    tx, SIDE_PAGE:false, document:{activeElement:draft}, globalPendingOpen:"old", globalPendingPage:0,
    mainUnreadIds:() => [], renderMainUnread() {}, globalAskDrafts:new Map(), globalPendingItems:() => [{type:"answer"}], globalPendingKey:() => "new",
    $:id => id === "#global-pending" ? modal : {classList:{toggle(){}}, setAttribute(){}}, setText(){}
  };
  const otherSession = load(redraw, ["syncGlobalPending", "globalPendingIndex", "isEditableActiveElement"]);
  otherSession.syncGlobalPending();
  assert.equal(modal.open, false);
  modal.open = true;
  const replacement = {
    focus(){ redraw.document.activeElement = this; },
    setSelectionRange(...args){ this.range = args; }
  };
  const redrawnCard = {querySelector:s => s === ".q-card" ? {} : s === '.q-other[data-q="0"]' ? replacement : null};
  Object.assign(redraw, {
    globalPendingKey:() => "old", globalPendingHeader(){}, globalPendingContent(){}, setHTML(){},
    patchKeyedList(list){ list.firstElementChild = redrawnCard; },
    renderPaneQuestions(){ redraw.document.activeElement = null; }
  });
  otherSession.syncGlobalPending();
  assert.equal(redraw.document.activeElement, replacement, "another call must not turn typing into shortcuts");
  assert.deepEqual(replacement.range, [1, 3, "forward"]);
  const missing = G.globalPendingHeader({ ...rows[0], v:null, pane:"w@other" });
  assert.match(missing, /w@other/);
  assert.doesNotMatch(missing, /Calico|本机/);

  // A long report stays out of the decision card. The Hub options are
  // visible before chat history loads, but only the matching entry can send.
  const opt = { kind:"opt", p:{ id:"report", summary:"计划已整理好", options:["A & B", "暂缓"] } };
  let report;
  gc.findChatEntryById = () => report;
  gc.busyReplyOpts = new Set();
  const unloaded = G.globalPendingContent(opt);
  assert.match(unloaded, /data-opt="A &#38; B" disabled/);
  assert.match(unloaded, /请前往原会话处理/);
  assert.doesNotMatch(unloaded, /aria-keyshortcuts|gp-confirm/);
  report = { role:"calico", options:opt.p.options, text:"### 方案\n" + "长报告\n".repeat(500) + "**清理哪些集群？**" };
  const decision = G.globalPendingContent(opt);
  assert.match(decision, />清理哪些集群？</);
  assert.match(decision, /data-opt="A &#38; B"><span><b>A &#38; B<\/b>.*gp-rec">推荐.*暂缓/s);
  assert.doesNotMatch(decision, /长报告|###|\*\*|gp-confirm/);
  opt.p.topic = "清理计划";
  assert.match(G.globalPendingContent(opt), />清理计划</, "use the topic even when the last line asks a question");
  report.text = "复杂报告";
  opt.p.summary = "~~~metrics\n结果|3|完成\n~~~";
  assert.match(G.globalPendingContent(opt), />清理计划</);
  opt.p.summary = "| 集群 | 计划 |";
  assert.match(G.globalPendingContent(opt), />清理计划</);
  delete opt.p.topic;
  for (const summary of ["选 A|B 还是 C|D？", "ps | grep job | wc -l || exit 1"]) {
    opt.p.summary = summary;
    assert.ok(G.globalPendingContent(opt).includes(">" + summary + "</div>"));
  }
  for (const summary of ["~~~metrics\n结果|3|完成\n~~~", "| 集群 | 计划 |", "--- | :---:", "**"]) {
    const check = { kind:"check", p:{ id:"report", summary } };
    assert.match(G.globalPendingContent(check), />有一项等你确认<.*标为已处理/);
  }
  report.options = ["已变更"];
  assert.match(G.globalPendingContent(opt), /data-opt="A &#38; B" disabled/);
  assert.doesNotMatch(G.globalPendingContent(opt), /aria-keyshortcuts|gp-confirm/);

  // 7. Click through the global queue. An ordinary option replies verbatim,
  // but a main-chat approval or tool choice must wait for confirmation.
  const original = "合并提单（保留配置文件）（推荐）";
  opt.p.options = report.options = [original, "run(a, b)"];
  gc.activeTodo = () => [opt.p];
  gc.allKnownEntries = () => [report];
  const buttons = G.globalPendingContent(opt);
  assert.ok(buttons.includes('data-opt="' + original + '"><span><b>合并提单</b><small>保留配置文件</small>'));
  assert.match(buttons, /<b>run\(a, b\)<\/b>/);
  assert.equal(buttons.match(/gp-rec/g).length, 1);
  const replies = [];
  const listeners = {};
  const submit = { disabled:true, dataset:{}, matches:(s) => s === ".gp-confirm" || s === ".reply-opt" };
  const option = { dataset:{opt:original}, matches:(s) => s === ".reply-opt", setAttribute:(k,v) => option[k]=v };
  const row = { querySelector:(s) => s === ".gp-confirm" ? submit : option["aria-pressed"] === "true" ? option : null };
  const click = (button, event = {}) => listeners.click({...event, target:{ closest(s) {
    if (s === ".gp-row") return row;
    if (s === "button") return button;
    if (!button) return s.includes(".gp-context summary") ? this : null;
    return s.split(", ").some((sel) => button.matches(sel)) ? button : null;
  }}});
  const steps = [], hits = [];
  gc.document = {};
  gc.performance = {now:() => 800};
  gc.globalPendingReadyAt = 0;
  gc.$ = (id) => ({open:true, addEventListener(k, fn) {
    listeners[id === "#gp-list" ? k : id + k] = fn;
  }, querySelector(s) { return {click:() => hits.push(s)}; }});
  gc.syncGlobalPending = (step) => steps.push(step);
  gc.setText = () => {};
  gc.handleQuickOptionClick = (ev, opts) => {
    assert.ok(opts.fromQueue);
    replies.push(ev.target.closest("button").dataset.opt);
  };
  G.bindGlobalPending();
  const showRow = () => {
    const item = G.globalPendingItems()[0];
    gc.globalPendingOpen = row._sideKey = G.globalPendingKey(item);
    return G.globalPendingContent(item);
  };
  assert.match(showRow(), /aria-keyshortcuts="1".*aria-keyshortcuts="2"/s);
  assert.equal(G.globalPendingShortcut(9), "");
  const keydown = (key, extra = {}) => listeners["#global-pendingkeydown"]({
    key, target:{}, preventDefault(){}, stopPropagation(){}, ...extra
  });
  for (const extra of [{repeat:true}, {isComposing:true}, {keyCode:229}, {ctrlKey:true}, {metaKey:true},
    {altKey:true}, {shiftKey:true}, {target:{tagName:"INPUT"}}, {target:{isContentEditable:true}}]) {
    keydown("1", extra);
    keydown("ArrowLeft", extra);
  }
  keydown("ArrowRight");
  keydown("2");
  assert.deepEqual(steps, [1]);
  assert.deepEqual(hits, ['[aria-keyshortcuts="2"]']);
  const tap = {detail:1, timeStamp:100, clientX:109, clientY:733};
  listeners["#gp-nextclick"](tap);
  await click(option, {...tap, timeStamp:170, clientX:115});
  assert.deepEqual(replies, [], "a second tap where the queue switched cannot answer the new request");
  gc.globalPendingReadyAt = 900;
  keydown("1");
  await click(option, {...tap, timeStamp:440, clientY:630});
  assert.equal(hits.length, 1);
  assert.equal(replies.length, 0, "a live replacement cannot take the preceding click");
  gc.globalPendingReadyAt = 0;
  listeners["#gp-contextclick"]({...tap, timeStamp:500});
  await click(option, {...tap, timeStamp:570});
  assert.deepEqual(replies, [], "collapsing the report can move an option under a second tap");
  await click(option, {...tap, timeStamp:580, clientY:661});
  assert.deepEqual(replies, [original]);
  report.approval_action = "feishu_reply";
  await click(option);
  assert.doesNotMatch(showRow(), /aria-keyshortcuts/);
  assert.match(showRow(), /aria-pressed="false".*gp-confirm reply-opt" disabled/);
  await click(option);
  assert.deepEqual(replies, [original]);
  await click(submit);
  assert.deepEqual(replies, [original, original]);

  delete report.approval_action;
  report.re = {entry:"older", who:"Calico"};
  assert.match(showRow(), /gp-confirm/);
  assert.equal(G.globalPendingItems()[0].type, "answer", "an unloaded reference is not a known approval");
  await click(option);
  assert.equal(replies.length, 2);
  const older = {id:"older", role:"calico"};
  gc.allKnownEntries = () => [report, older];
  await click(submit);
  assert.equal(replies.length, 2, "an old confirmation cannot answer after the parent loads");
  assert.match(showRow(), /aria-keyshortcuts="1"/);
  older.approval_action = "feishu_reply";
  assert.equal(G.globalPendingItems()[0].type, "approve");
  gc.allKnownEntries = () => [report];
  report.re.who = "你";
  assert.match(showRow(), /aria-keyshortcuts="1"/);

  gc.activeTodo = () => [entry];
  entry.ask = { id:"file", call:{kind:"write", note:"⚠ Timeout in 1:36"}, choices:[{act:"once", label:"允许"}] };
  gc.askChoiceSaid = (c) => c.label;
  gc.askSending.clear();
  submit.disabled = true;
  option.dataset = {choice:"0"};
  option["aria-pressed"] = "false";
  const beforeTick = showRow();
  assert.doesNotMatch(beforeTick, /aria-keyshortcuts/);
  assert.match(beforeTick, /⚠ Timeout<.*gp-confirm" disabled/);
  await click(option);
  assert.equal(asked.length, 3);
  entry.ask.call.note = "⚠ Timeout in 1:35";
  const afterTick = G.globalPendingItems()[0];
  assert.equal(G.globalPendingKey(afterTick), row._sideKey);
  assert.equal(G.globalPendingContent(afterTick), beforeTick, "the ticking clock cannot reset an approval");
  await click(submit);
  assert.deepEqual(asked[3], {pane:"w", id:"file", choice:0});

  // A queue's single ordinary question sends on a fresh click only. The
  // composer's previous selection and a custom answer both stay drafts.
  const queue = { hidden:true, querySelectorAll:() => [], querySelector:() => null };
  const qCard = G.globalPendingItems().find((item) => item.g);
  gc.globalPendingOpen = row._sideKey = G.globalPendingKey(qCard);
  const qSent = [];
  gc.api = async (_, opts) => { qSent.push(JSON.parse(JSON.stringify(opts.body))); return {ok:true}; };
  gc.syncGlobalPending = () => G.renderPaneQuestions(qPane, queue);
  G.pickPaneQuestion(qCard.g, 0, 0);
  gc.syncGlobalPending();
  assert.match(queue.innerHTML, /data-q-opt="1"[^>]*data-q-instant aria-keyshortcuts="2"/);
  assert.doesNotMatch(queue.innerHTML, /data-q-submit|data-q-opt="-1"[^>]*data-q-instant/);
  const select = (j, event) => click({dataset:{q:"0", qOpt:String(j)}, closest:() => queue,
    matches:(s) => s === "[data-q-opt]" || (j >= 0 ? s.includes("[data-q-instant]") : s === '[data-q-opt="-1"]')}, event);
  await select(-1, {...tap, timeStamp:1000});
  assert.match(queue.innerHTML, /q-other.*data-q-submit disabled/);
  await select(1, {...tap, timeStamp:1070});
  assert.equal(qSent.length, 0, "opening Other cannot turn a double tap into an answer");
  await select(1);
  assert.deepEqual(qSent, [{call:"call_1", interaction:"call", answers:[{index:0, answer:"保留"}]}]);
  gc.qSends.delete(qCard.g.key); // the stale row itself must stop this click, even without the send hold
  qPane.questions[0].secret = true;
  await select(0);
  assert.equal(qSent.length, 1, "a stale button cannot submit a changed question");
  for (const qs of [qPane.questions, [{...qPane.questions[0], secret:false}, {...qPane.questions[0], index:1}]]) {
    G.renderPaneQuestions({...qPane, questions:qs}, queue);
    assert.match(queue.innerHTML, /data-q-submit/);
    assert.doesNotMatch(queue.innerHTML, /data-q-instant|aria-keyshortcuts/);
  }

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
