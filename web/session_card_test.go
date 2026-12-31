package web

import (
	"os"
	"path/filepath"
	"testing"
)

// The card beside a personal chat: my messages over the whole log by the hub's overview, read again
// as the chat changes, to jump back to. Its chat keeps the main chat's column on wide screens unless
// the notebook card is put away.
func TestSessionCard(t *testing.T) {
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
const css = fs.readFileSync("css/05-notebook-sidecard.css", "utf8");
const i18n = fs.readFileSync("i18n.js", "utf8");
// A promise never settled would end the run early with nothing failed: finishing is part of the test.
let finished = false;
process.on("exit", () => { if (!finished) { console.error("the test did not run to its end"); process.exitCode = 1; } });
// A top-level function of the bundle, up to its closing brace at the same indent
// (brace counting would trip over the "{" strings in the plan parser).
function extractFn(name) {
  const idx = src.indexOf("\n  function " + name + "(") >= 0 ? src.indexOf("\n  function " + name + "(") : src.indexOf("\n  async function " + name + "(");
  assert.ok(idx >= 0, "missing " + name);
  const end = src.indexOf("\n  }\n", idx);
  assert.ok(end > idx, "unterminated " + name);
  return src.slice(idx + 1, end + 4);
}

const cls = () => ({ s: new Set(), toggle(c, on) { if (on) this.s.add(c); else this.s.delete(c); }, contains(c) { return this.s.has(c); }, add(c) { this.s.add(c); }, remove(c) { this.s.delete(c); } });
const el = () => ({ hidden: true, textContent: "", innerHTML: "", style: { setProperty() {} }, scrollTop: 0, scrollHeight: 0,
  classList: cls(), attrs: {}, setAttribute(k, v) { this.attrs[k] = v; } });
const mk = () => ({ root: el(), thread: { _serverPlan: null }, label: el(), meta: el(), list: el(), empty: el(),
  cmds: el(), cmdsLabel: el(), cmdsMeta: el(), cmdsList: el(), rail: { querySelectorAll: () => [] }, open: {}, tickTimer: 0,
  ov: null, ovV: "", ovURL: "", ovLogin: ctx.loginSeq, ovCache: new Map(), ovGen: 0, ovTimer: 0, ovBusy: null, ovAgain: false, ovFailed: false, raw: false, listSig: "", cur: "", curRAF: 0, jumpSeq: 0 });
let lang = "zh";
const calls = [], opened = [], fmtAt = [], read = [];
const ctx = vm.createContext({
  SESS_OVERVIEW_EVERY_MS: 2000, curLang: () => lang, calls, echoListed() {}, loginSeq: 1, AbortController, TextEncoder,
  sessSubTargets: new Map(), openWorkerDrawer: (o) => opened.push(o), formatCalendarTimeCompact: (ms) => (ms ? (fmtAt.push(ms), "03:25") : ""),
  normalizeToolView: (m) => ({ name: m.name, error: false }), tlFormatDurMs: (ms) => Math.round(ms / 1000) + "s",
  tlInferCategory: () => "other", tlVerbLabel: () => "调用", tlParseDiffStat: () => null, tlSummaryFromText: (x) => x || "",
  activeWorkerKey: null, wdHistId: "", wdSeq: 0, // no drawer open
  queueMicrotask: (fn) => Promise.resolve().then(fn), threadMsgs: () => [],
  tx: (k, fb, v) => fb.replace(/\{(\w+)\}/g, (_, n) => v[n]),
  esc: (x) => String(x ?? "").replace(/[&<>"]/g, (c) => "&#" + c.charCodeAt(0) + ";"),
  setText: (e, s) => { if (e) e.textContent = String(s ?? ""); }, setHTML: (e, s) => { e.innerHTML = s; },
  // The sub-agents have their own test (agent_graph_test.go): here, who stands out at each draw.
  forgetGraph() {}, readSub: (x) => { read.push(x.id); return x.status === "done"; }, drawGraph: (c) => { c.drawn = (c.drawn || 0) + 1; c.subs = (c.ov?.subagents || []).filter((x) => ctx.sessStandsOut(c, x)).map((x) => x.id).join(); },
  parseUserParts: (raw) => ({ bodyRaw: raw.replace(/\[image:[^\]]*\]\s*/g, ""), imgs: [] }),
  firstCleanThreadLine: (t) => t.split("\n").map((l) => l.trim()).find(Boolean) || "",
  setTimeout: (fn, ms) => { if (ms === 50) return Promise.resolve().then(fn); calls.push("timer"); return 1; }, clearTimeout() {},
});
vm.runInContext(["clearSessCard", "setSessCardRaw", "openSessCard", "pokeSessOverview", "fetchSessOverview",
  "sessTurnLabel", "renderSessOverview", "jumpToSessTurn", "sessTurnNode", "dropSessJumps", "syncSessTurnCur",
  "showSessCur", "renderSessCmds", "sessStandsOut", "scIcon", "tickSess", "sessSubStatus", "openSessSub", "openSessRunning", "syncSessSubDrawer", "refreshSessSubDrawer", "settleSessCalls", "jumpToSessCall",
  "workerLiveCtx", "idleLiveCtx", "endedLiveCtx", "sessEnded", "syncSessCardEnded", "buildTlStep", "renderTlStep",
  "sessSubOpen", "sessHold", "sessPollIn", "sessStopped", "sessRunning", "sessCmdStatus", "sessCmdTook", "loadSessCmd"].map(extractFn).join("\n")
  + src.slice(src.indexOf("  const SC_ICONS = "), src.indexOf("  function scIcon("))
  + "\n;globalThis.__t = { clearSessCard, setSessCardRaw, openSessCard, pokeSessOverview, fetchSessOverview, renderSessOverview, jumpToSessTurn, dropSessJumps, syncSessTurnCur, openSessSub, openSessRunning, jumpToSessCall, syncSessSubDrawer, workerLiveCtx, refreshSessSubDrawer, syncSessCardEnded, buildTlStep, renderTlStep, loadSessCmd, sessSubOpen };", ctx);
// syncSessTurnCur reads the page; until the test sets one up there is none to read.
ctx.scroller = () => ({ getBoundingClientRect: () => ({ height: 0 }) });
const T = ctx.__t;
const sub = (id) => ctx.sessSubTargets.get(id) || null;

(async () => {
  // Shown with its heading as soon as the chat reads a log, before the list is in.
  const c = mk();
  c.ovURL = "/api/panes/w1%3Ap1/overview";
  T.renderSessOverview(c);
  assert.ok(!c.root.hidden && c.label.textContent === "我的消息" && c.meta.textContent === "" && c.empty.hidden, "a heading before the list is in");
  // The list: my messages as the chat shows them (the hub lists mine only, a compaction's prompt is none).
  c.ov = { v: "1.3.2", turns: [
    { id: "turn-0", at: 0, started_at: 1797868980000, text: "把位置对齐\n第二行" },
    { id: "turn-200", at: 200, started_at: 1797868980000, text: "[image:/tmp/a.png] 看这张图" },
  ] };
  c.ovV = "1.3.2";
  T.renderSessOverview(c);
  assert.ok(c.list.innerHTML === "" && c.empty.hidden && c.meta.textContent === "", "no rows before the chat's own messages: nothing to jump to yet");
  c.thread._msgs = [];
  T.renderSessOverview(c);
  assert.ok(c.list.innerHTML === "" && c.empty.hidden, "the chat empty for now: nothing to jump to yet either");
  c.thread._msgs = [{ kind: "user", turn_id: "turn-200" }];
  T.renderSessOverview(c);
  assert.match(c.list.innerHTML, /^<li><button type="button" class="sc-turn" data-turn="turn-0" title="把位置对齐"><span class="sc-turn-label">把位置对齐<\/span><span class="sc-turn-time" aria-hidden="true">03:25<\/span><\/button><\/li><li><button type="button" class="sc-turn" data-turn="turn-200" title="看这张图"><span class="sc-turn-label">看这张图<\/span><span class="sc-turn-time" aria-hidden="true">03:25<\/span><\/button><\/li>$/);
  assert.deepEqual(fmtAt.splice(0, 2), [1797868980000, 1797868980000], "each row asks its send time");
  assert.equal(c.meta.textContent, "2");
  assert.equal(c.empty.hidden, true);

  // Leaving what it showed: the list and the stream's plan go; the heading stays for the log it reads, none without one.
  c.thread._serverPlan = { kind: "tool", name: "TodoWrite" };
  T.clearSessCard(c);
  assert.ok(c.thread._serverPlan === null && c.list.innerHTML === "" && c.meta.textContent === "" && c.empty.hidden && !c.root.hidden);
  c.ovURL = "";
  T.renderSessOverview(c);
  assert.equal(c.root.hidden, true, "no log read: no card");

  // Reading the list: v says what the card has; "same" changes nothing; a response for a log left behind is dropped.
  const asked = [];
  let answer = null;
  ctx.api = async (u) => { asked.push(u); return answer; };
  answer = { v: "1.1.0", turns: [{ id: "turn-5", at: 5, text: "hello" }] };
  T.openSessCard(c, "/api/panes/w1%3Ap1/overview");
  assert.equal(c.root.hidden, false, "shown at once");
  await new Promise((r) => setImmediate(r));
  assert.equal(asked.pop(), "/api/panes/w1%3Ap1/overview?v=");
  assert.equal(c.ovV, "1.1.0");
  answer = { v: "1.1.0", same: true };
  await T.fetchSessOverview(c);
  assert.equal(asked.pop(), "/api/panes/w1%3Ap1/overview?v=1.1.0");
  assert.equal(c.ov.turns.length, 1, "same: nothing changes");
  const kept = { log: "page/one" };
  ctx.getThreadEarlierCache = () => kept;
  c.thread._pages = { log: kept.log };
  answer = { v: "1.2.0", log: "page/two", turns: c.ov.turns };
  await T.fetchSessOverview(c);
  assert.ok(asked.pop().endsWith("?v=1.1.0&log=page%2Fone"));
  assert.equal(kept.log, "page/two");
  answer = { v: "1.2.0", same: true, log: "page/three" };
  await T.fetchSessOverview(c);
  assert.ok(asked.pop().endsWith("?v=1.2.0&log=page%2Ftwo"));
  assert.equal(c.thread._pages.log, "page/three");
  assert.equal(kept.log, c.ov.log);
  c.thread._pages = null;
  // A slow read of the old log neither blocks the new log's read nor lands after it.
  const waiting = [];
  ctx.api = (u) => new Promise((r) => waiting.push({ u, r }));
  const slow = T.fetchSessOverview(c);
  T.openSessCard(c, "/api/transcript/overview?kind=codex&session=s");
  assert.equal(waiting.length, 2, "the new log is read right away");
  waiting[1].r({ v: "2.0.0" });
  await new Promise((r) => setImmediate(r));
  waiting[0].r({ v: "9.9.9", turns: [{ id: "turn-1", at: 1, text: "old" }] });
  await slow;
  assert.equal(c.ovV, "2.0.0", "the answer about the old log is dropped");
  // An empty log says so under its heading, drawn by the chat or not (a fresh pane has no log to draw).
  assert.ok(!c.root.hidden && !c.empty.hidden && c.meta.textContent === "");
  const drawn = c.thread._msgs;
  c.thread._msgs = null;
  T.renderSessOverview(c);
  assert.ok(!c.root.hidden && !c.empty.hidden, "nothing drawn yet: the empty list says so too");
  c.thread._msgs = drawn;
  T.renderSessOverview(c);
  assert.equal(c.empty.textContent, "发出的消息会列在这里，点一下可以跳回去");
  // Asked again while a read is on its way: one more read once it is back.
  waiting.length = 0;
  const first = T.fetchSessOverview(c);
  T.fetchSessOverview(c); T.fetchSessOverview(c);
  assert.equal(waiting.length, 1);
  waiting[0].r({ v: "2.0.0", same: true });
  await first;
  assert.equal(waiting.length, 2, "the read asked meanwhile runs once");
  waiting[1].r({ v: "2.0.0", same: true });
  await new Promise((r) => setImmediate(r));
  // The chat changing reads it again, once per couple of seconds.
  calls.length = 0;
  T.pokeSessOverview(c); T.pokeSessOverview(c);
  assert.equal(calls.join(), "timer");
  // A finished log (history) is read once: its draws ask nothing again; a live log opened next does again.
  calls.length = 0;
  T.openSessCard(c, "/api/transcript/overview?kind=codex&session=s2", true);
  T.pokeSessOverview(c);
  assert.equal(calls.length, 0, "a finished log: no read again, no timer");
  T.openSessCard(c, "/api/panes/w1%3Ap1/overview");
  T.pokeSessOverview(c);
  assert.ok(calls.length === 0 && c.ovAgain, "a live log: read again as it changes, once the read on its way is back");
  // The hub keeps no list for it (an older computer, a session kept in a database): no card, till a read brings one.
  ctx.api = async () => { throw new Error("no_overview"); };
  T.openSessCard(c, "/api/external/x/overview");
  await new Promise((r) => setImmediate(r));
  assert.equal(c.root.hidden, true);
  ctx.api = async () => ({ v: "3.0.0", turns: [] });
  await T.fetchSessOverview(c);
  assert.equal(c.root.hidden, false);
  // A read failing once the list is in (a session that just ended, its pane's agent gone): the list stays.
  ctx.api = async () => { throw new Error("gone"); };
  await T.fetchSessOverview(c);
  assert.ok(c.ovFailed && !c.root.hidden, "a list once read stays");
  // A pane with no log yet answers with no version at all, and its stream sends no messages: an empty
  // list all the same, said so.
  c.thread._msgs = null;
  ctx.api = async () => ({ v: "" });
  T.openSessCard(c, "/api/panes/w2%3Ap1/overview");
  await new Promise((r) => setImmediate(r));
  assert.ok(!c.root.hidden && !c.empty.hidden, "an empty pane says so");
  // Raw terminal text instead of a log: no card, its read kept; drawing a log again brings it back.
  const genNow = c.ovGen;
  T.setSessCardRaw(c, true);
  assert.equal(c.root.hidden, true);
  T.setSessCardRaw(c, false);
  assert.ok(!c.root.hidden && c.ovGen === genNow, "the read on its way is kept");

  // The same sid on a pane and its history page. Extra lines above a paragraph do not
  // change where it sits in the viewport. The cache alone cannot consume the position.
  {
    const sc = { scrollTop: 300, getBoundingClientRect: () => ({ top: 60 }) };
    const block = { getBoundingClientRect: () => ({ top: 90 }) };
    const seg = { dataset: { segKey: "rep:0" }, getBoundingClientRect: () => ({ top: -100, bottom: 900 }) };
    const turn = { dataset: { turnId: "turn-30" }, children: [seg], getBoundingClientRect: seg.getBoundingClientRect };
    const card = { jumpSeq: 1, thread: { _turnIds: ["turn-30"] } }, th = card.thread;
    const box = vm.createContext({
      paneLands: "", chatPlaces: new Map(), canonSid: k => k, extDraftScope: id => "x:" + id, sessCardOf: () => card, scroller: () => sc, getThreadTurnNodes: () => [turn], turnAt: () => -1,
      pickCalicoAnchorBlock: () => ({ blockOffset: -5, blockPath: [4], blockTag: "P" }),
      resolveCalicoAnchorBlock: (n, snap) => n === seg && snap.blockPath[0] === 4 ? block : null,
      cancelThreadScrollPin() {}, stopStreamBottomFollow() {}, markProgrammaticScroll() {}, armThreadAnchorPin() {},
    });
    vm.runInContext(["chatPlaceKey", "openChatPlace", "saveChatPlace", "restoreChatPlace", "chatPlaceNode", "applyChatPlace", "findNodeByTurnId", "findNodeByAnchorKey"].map(extractFn).join("\n"), box);
    box.openChatPlace(th, "x:h:1");
    box.extDraftScope = () => "s1"; // the list came in after the page opened
    th._expandedPromptKeys = new Set(["a"]);
    box.saveChatPlace(th, sc, { atBottom: false, scrollTop: 300 });
    box.openChatPlace(th, "s2");
    assert.ok(!th._restore && !th._expandedPromptKeys);
    box.openChatPlace(th, "s1");
    assert.ok(th._expandedPromptKeys.has("a"));
    box.restoreChatPlace(card, th._restore);
    assert.ok(th._restore);
    assert.equal(sc.scrollTop, 335, "same paragraph, five pixels above the viewport");
    th._msgs = [];
    box.restoreChatPlace(card, th._restore);
    assert.equal(th._restore, null);
    th._chatView = { hasCurrentRun: () => false };
    assert.equal(box.saveChatPlace(th, sc, { atBottom: true }), null, "a pane changing runs cannot overwrite the old conversation");
    th._chatView = { hasCurrentRun: () => true };
    box.saveChatPlace(th, sc, { atBottom: true });
    box.openChatPlace(th, "s1");
    assert.equal(th._restore, null, "leaving at the bottom resumes following");
    box.earlierCursor = () => 100;
    let paged;
    box.jumpToSessTurn = (c, id, at) => { paged = [id, at]; };
    box.restoreChatPlace(card, { turnId: "turn-30", at: 30 });
    assert.deepEqual(paged, ["turn-30", 30], "the same turn id on a partial tail still needs its earlier page");
    const group = { id: "turn-30", rawItems: [{ msg: { turn_id: "turn-30" } }], segments: [{ segKey: "cut" }] };
    th._grp = { turns: [group] };
    seg.dataset = { capsule: "cut", anchorKey: "cap:step50" };
    const place = box.saveChatPlace(th, sc, { atBottom: false, scrollTop: 120 });
    assert.ok(place.cutWork && place.at === 100);
    group.segments = [{ segKey: "first", line: 40, work: { last_line: 98 } },
      { segKey: "full", line: 99, work: { last_line: 210 } }];
    seg.dataset = { capsule: "full", anchorKey: "cap:step49" };
    assert.equal(box.chatPlaceNode(th, place), seg, "a run initially cut midway restores to the full block");
    seg.dataset = { segKey: "cards:tasks" };
    assert.equal(box.saveChatPlace(th, sc, { atBottom: false }).segKey, "cards:tasks", "a card on a partial turn has no paragraph anchor");
    // The previous page was already joined above a tool run cut in two by
    // the live tail. A resumed log folds both halves and a repeated user.
    group.user = { msg: { turn_id: "turn-30" } };
    seg.dataset = { capsule: "second", segKey: "cap:second", anchorKey: "cap:@150" };
    const joined = box.saveChatPlace(th, sc, { atBottom: false });
    assert.equal(joined.at, 150);
    seg.dataset = { capsule: "full", anchorKey: "cap:@99" };
    group.user.msg.turn_id = "turn-10";
    assert.equal(box.chatPlaceNode(th, joined), seg, "same run after a repeat was folded");
    group.segments[1].line = 160;
    assert.ok(!box.chatPlaceNode(th, joined), "later tools cannot stand in for an earlier run that slid out");
  }

  // Jumping: onto my message's turn when the chat has loaded it; a repeat the chat folded into the
  // turn before it lands there; not loaded (the tail may start mid-turn, its reply filed under the
  // same id): a hint, and the chat stays put.
  const toasts = [];
  const target = { dataset: { turnId: "turn-100" }, getBoundingClientRect: () => ({ top: 500 }) };
  const later = { dataset: { turnId: "turn-900" }, getBoundingClientRect: () => ({ top: 900 }) };
  let msgs = [{ kind: "user", turn_id: "turn-100" }, { kind: "user", turn_id: "turn-140" }, { kind: "assistant", turn_id: "turn-140" }, { kind: "user", turn_id: "turn-900" }];
  const sc = { scrollTop: 100, getBoundingClientRect: () => ({ top: 60 }) };
  Object.assign(ctx, {
    scroller: () => sc, getThreadTurnNodes: () => [target, later], threadMsgs: () => msgs, toast: (m) => toasts.push(m),
    cancelThreadScrollPin() {}, stopStreamBottomFollow() {}, markProgrammaticScroll() {}, armThreadAnchorPin() {},
  });
  T.jumpToSessTurn(c, "turn-100");
  assert.equal(sc.scrollTop, 100 + 500 - 60 - 12);
  assert.deepEqual({ ...c.jumped }, { id: "turn-100", st: 100 + 500 - 60 - 12 }, "the card keeps the message jumped to, for its highlight");
  {
    const saved = sc.scrollTop, requests = [], url = "/api/panes/p1/overview", a = mk();
    ctx.api = (path, { signal }) => new Promise((resolve) => requests.push({ path, resolve, signal }));
    const flush = () => new Promise((r) => setImmediate(r));
    let currentRun = true;
    ctx.redrawOnLiveChange = () => {};
    ctx.turnAt = (m) => Number(m.turn_id.slice(5));
    ctx.showsPaneRun = () => currentRun;
    const tail = [{ kind: "user", turn_id: "turn-100", text: "my turn" },
      { kind: "assistant", text: "answer" }, { kind: "user", turn_id: "turn-900", text: "question", replies: [{ answer: "yes" }] }];
    a.thread = { id: "thread", _msgs: tail };
    T.openSessCard(a, url);
    T.renderSessOverview(a, tail);
    assert.ok(a.meta.textContent === "2" && a.list.innerHTML.includes("yes") && !a.list.innerHTML.includes("answer"));
    const overview = { v: "A", turns: [{ id: "turn-1", at: 1, text: "earlier" }, { id: "turn-100", at: 100, text: "my turn" }, { id: "turn-900", at: 900, text: "yes" }] };
    requests[0].resolve(overview);
    await flush();
    assert.equal(a.meta.textContent, "3", "the list replaces the tail, no duplicates");
    T.clearSessCard(a);
    a.thread._msgs = null;
    T.openSessCard(a, url);
    assert.ok(requests[1].path.endsWith("?v=A") && !a.ov && a.list.innerHTML === "", "the kept list waits for confirmation");
    T.renderSessOverview(a, tail);
    assert.equal(a.meta.textContent, "2", "show the cached tail on return");
    const hold = ctx.threadMsgs;
    ctx.threadMsgs = () => [];
    Object.assign(ctx, { paneLands: "", chatPlaces: new Map(), canonSid: k => k, sessCardOf: () => a });
    vm.runInContext(["chatPlaceKey", "openChatPlace", "saveChatPlace"].map(extractFn).join("\n"), ctx);
    a.thread._turnIds = ["turn-100", "turn-900"];
    ctx.openChatPlace(a.thread, "s1");
    await T.jumpToSessTurn(a, "turn-100");
    assert.equal(sc.scrollTop, saved + 500 - 60 - 12, "a cached turn can be jumped to before the live read");
    assert.equal(a.thread._restore.at, 100, "the incoming live view will keep the jump");
    ctx.saveChatPlace(a.thread, sc, { atBottom: false, scrollTop: sc.scrollTop });
    ctx.openChatPlace(a.thread, "s2");
    assert.equal(a.thread._restore, null);
    ctx.openChatPlace(a.thread, "s1");
    assert.equal(a.thread._restore?.turnId, "turn-100", "leaving before the live read keeps the cached jump");
    ctx.threadMsgs = hold;
    sc.scrollTop = saved;
    requests[1].resolve({ v: "A", same: true });
    await flush();
    assert.equal(a.meta.textContent, "2", "older rows wait for a paging cursor");
    a.thread._msgs = tail;
    T.renderSessOverview(a, tail);
    assert.ok(a.ov === overview && a.meta.textContent === "3", "confirmed by version on return");
    T.fetchSessOverview(a);
    T.clearSessCard(a);
    assert.ok(requests[2].signal.aborted, "leaving cancels the pending read");
    currentRun = false;
    a.thread._msgs = null;
    T.openSessCard(a, url);
    T.renderSessOverview(a, tail);
    assert.equal(a.list.innerHTML, "", "same pane, different run: no previous tail");
    requests[2].resolve(overview);
    requests[3].resolve({ v: "B", turns: [{ id: "turn-1", at: 1, text: "new run" }] });
    await flush();
    assert.equal(a.list.innerHTML, "", "no jump before the current run is drawn");
    currentRun = true;
    a.thread._msgs = [{ kind: "user", turn_id: "turn-1", text: "new run" }];
    T.renderSessOverview(a, a.thread._msgs);
    assert.ok(a.meta.textContent === "1" && a.list.innerHTML.includes("new run") && !a.list.innerHTML.includes("earlier"));
    T.clearSessCard(a);
    a.thread._msgs = null;
    ctx.loginSeq++;
    T.openSessCard(a, url);
    T.renderSessOverview(a, tail);
    assert.equal(a.list.innerHTML, "", "no cached preview from another sign-in");
    assert.ok(requests[4].path.endsWith("?v="), "another sign-in never sends the previous version");
    ctx.loginSeq++;
    requests[4].resolve(overview);
    await flush();
    assert.equal(a.ov, null, "a response after sign-out is dropped");
  }
  sc.scrollTop = 0;
  T.jumpToSessTurn(c, "turn-140");
  assert.equal(sc.scrollTop, 500 - 60 - 12, "a folded repeat lands on the turn it was folded into");
  sc.scrollTop = 0;
  msgs = [{ kind: "assistant", turn_id: "turn-0" }, { kind: "user", turn_id: "turn-900" }];
  ctx.getThreadTurnNodes = () => [{ dataset: { turnId: "turn-0" }, getBoundingClientRect: () => ({ top: 200 }) }, later];
  T.jumpToSessTurn(c, "turn-0");
  assert.equal(sc.scrollTop, 0, "not onto a reply the chat files under my first message's id");
  assert.equal(toasts.pop(), "这条消息还没加载，往上滚动可以加载更早的消息");
  // A sub-agent's call: onto its card in that turn, glowing once; one folded out of sight lands on the turn.
  const callEl = { getClientRects: () => [1], getBoundingClientRect: () => ({ top: 700 }), offsetWidth: 1, classList: cls() };
  let shown = callEl;
  c.thread.querySelector = (sel) => (sel === '[data-step-id="tool:b1"]' ? shown : null);
  ctx.CSS = { escape: (s) => s };
  sc.clientHeight = 300;
  await T.jumpToSessCall({ card: c, sub: { call: "tool:b1", turn: "turn-900", at: 900 } });
  assert.equal(sc.scrollTop, 700 - 60 - 100);
  assert.ok(callEl.classList.contains("is-located"));
  sc.scrollTop = 0;
  shown = { getClientRects: () => [] };
  await T.jumpToSessCall({ card: c, sub: { call: "tool:b1", turn: "turn-900", at: 900 } });
  assert.equal(sc.scrollTop, 900 - 60 - 12, "folded away: onto its turn");
  sc.scrollTop = 0;

  // Not loaded, but the overview says where its line starts: once the page on its way has landed,
  // all from there on comes in with one read, then onto it.
  const older = { dataset: { turnId: "turn-300" }, getBoundingClientRect: () => ({ top: 300 }) };
  let nodes = [later], cursorNow = 900, land = null;
  const froms = [];
  Object.assign(ctx, {
    getThreadTurnNodes: () => nodes, earlierCursor: () => cursorNow,
    loadEarlier: async (th, opts) => { froms.push(opts.from); msgs = [{ kind: "user", turn_id: "turn-300" }, ...msgs]; nodes = [older, ...nodes]; cursorNow = 300; },
  });
  c.ov = { turns: [{ id: "turn-300", at: 300, text: "older" }, { id: "turn-50", at: 50, text: "oldest" }, { id: "turn-10", at: 10, text: "first" }] };
  Object.assign(c.thread, { offsetParent: {}, _earlierGen: 1, _loadingEarlier: true, _earlierLoad: new Promise((r) => { land = r; }) });
  const jumping = T.jumpToSessTurn(c, "turn-300");
  await new Promise((r) => setImmediate(r));
  assert.deepEqual(froms, [], "a page on its way lands first");
  c.thread._loadingEarlier = false; land();
  await jumping;
  assert.deepEqual(froms, [300]);
  assert.equal(sc.scrollTop, 300 - 60 - 12);
  // The chat moving on to another log while it reads: it stays put, without a hint.
  ctx.loadEarlier = async () => { c.thread._earlierGen = 2; };
  sc.scrollTop = 7;
  await T.jumpToSessTurn(c, "turn-50");
  assert.ok(sc.scrollTop === 7 && toasts.length === 0);
  // The latest click wins: one waiting on a page stays put once that lands.
  froms.length = 0;
  ctx.loadEarlier = async (th, opts) => { froms.push(opts.from); };
  Object.assign(c.thread, { _loadingEarlier: true, _earlierLoad: new Promise((r) => { land = r; }) });
  const waiting50 = T.jumpToSessTurn(c, "turn-50");
  T.jumpToSessTurn(c, "turn-900");
  assert.equal(sc.scrollTop, 7 + 900 - 60 - 12, "a loaded message: onto it at once");
  c.thread._loadingEarlier = false; land();
  await waiting50;
  assert.ok(froms.length === 0 && sc.scrollTop === 7 + 900 - 60 - 12, "the earlier click gives way");
  // The live view moving the cursor drops a read: asked again, three reads besides waiting on a page.
  let reads = 0;
  ctx.loadEarlier = async (th, opts) => {
    froms.push(opts.from);
    if (++reads < 3) { cursorNow -= 20; return; }
    msgs = [{ kind: "user", turn_id: "turn-50" }, ...msgs];
    nodes = [{ dataset: { turnId: "turn-50" }, getBoundingClientRect: () => ({ top: 100 }) }, ...nodes];
  };
  Object.assign(c.thread, { _loadingEarlier: true, _earlierLoad: new Promise((r) => { land = r; }) });
  sc.scrollTop = 0;
  const advancing = T.jumpToSessTurn(c, "turn-50");
  c.thread._loadingEarlier = false; land();
  await advancing;
  assert.deepEqual(froms, [50, 50, 50]);
  assert.equal(sc.scrollTop, 100 - 60 - 12);
  // A jump asks even after a failed page, and a failed read shows only its own error.
  froms.length = 0;
  c.thread._earlierFailed = true;
  ctx.loadEarlier = async (th, opts) => { froms.push(opts.from + ":" + th._earlierFailed); th._earlierFailed = true; };
  await T.jumpToSessTurn(c, "turn-10");
  assert.deepEqual(froms, ["10:false"]);
  assert.equal(toasts.length, 0);
  // Leaving the chat while a jump waits on a page: that jump never lands, the chat back on screen or not.
  froms.length = 0;
  c.thread._earlierFailed = false;
  ctx.sessCards = [c];
  ctx.loadEarlier = async (th, opts) => { froms.push(opts.from); };
  Object.assign(c.thread, { _loadingEarlier: true, _earlierLoad: new Promise((r) => { land = r; }) });
  sc.scrollTop = 7;
  const left = T.jumpToSessTurn(c, "turn-10");
  T.dropSessJumps();
  c.thread._loadingEarlier = false; land();
  await left;
  assert.ok(froms.length === 0 && sc.scrollTop === 7 && toasts.length === 0, "a jump from a chat left stays put");
  // Leaving the chat while it reads: no hint on the page shown next.
  froms.length = 0;
  c.thread._earlierFailed = false;
  ctx.loadEarlier = async (th, opts) => { froms.push(opts.from); th.offsetParent = null; };
  sc.scrollTop = 7;
  await T.jumpToSessTurn(c, "turn-10");
  assert.ok(froms.length === 1 && sc.scrollTop === 7 && toasts.length === 0);
  c.thread.offsetParent = {};
  // Its stream reconnecting opens the chat again: a jump on its way goes on.
  froms.length = 0;
  ctx.loadEarlier = async (th, opts) => {
    froms.push(opts.from);
    msgs = [{ kind: "user", turn_id: "turn-10" }, ...msgs];
    nodes = [{ dataset: { turnId: "turn-10" }, getBoundingClientRect: () => ({ top: 200 }) }, ...nodes];
  };
  Object.assign(c.thread, { _loadingEarlier: true, _earlierLoad: new Promise((r) => { land = r; }) });
  const reconnecting = T.jumpToSessTurn(c, "turn-10");
  T.openSessCard(c, c.ovURL);
  c.thread._loadingEarlier = false; land();
  await reconnecting;
  assert.ok(froms.length === 1 && sc.scrollTop === 7 + 200 - 60 - 12, "opening the chat again does not drop the jump");

  // The message I read: the turn under the reading line. A read begun mid-turn files its head under that
  // turn (the hub's ids), so the head reads as that message even before its line is loaded.
  const rows = [{ dataset: { turn: "turn-0" } }, { dataset: { turn: "turn-200" } }].map((b) => ({ ...b, offsetTop: 0, offsetHeight: 20,
    classList: { on: false, toggle(_, v) { this.on = v; } }, setAttribute() {}, removeAttribute() {} }));
  c.list.childElementCount = 2; c.root.offsetParent = {}; c.cur = "";
  c.list.querySelectorAll = () => rows;
  c.list.clientHeight = 200;
  c.thread.getBoundingClientRect = () => ({ left: 0, width: 800 });
  c.thread.contains = () => true;
  ctx.getComputedStyle = () => ({ paddingLeft: "0", paddingRight: "0" });
  ctx.scroller = () => ({ clientHeight: 600, getBoundingClientRect: () => ({ top: 0, height: 600 }) });
  let under = "turn-0";
  ctx.document = { elementFromPoint: () => ({ closest: () => ({ dataset: { turnId: under } }) }) };
  msgs = [{ kind: "assistant", turn_id: "turn-0" }];
  T.syncSessTurnCur(c);
  assert.equal(c.cur, "turn-0", "a mid-turn head is its turn's");
  assert.equal(rows[0].classList.on, true);
  under = "turn-200";
  T.syncSessTurnCur(c);
  assert.ok(c.cur === "turn-200" && !rows[0].classList.on && rows[1].classList.on);
  // At the chat's end the last one, though a short last turn leaves the one before under the reading line.
  const end = { clientHeight: 600, scrollTop: 400, scrollHeight: 1000, getBoundingClientRect: () => ({ top: 0, height: 600 }) };
  ctx.scroller = () => end;
  ctx.getThreadTurnNodes = () => [{ dataset: { turnId: "turn-0" } }, { dataset: { turnId: "turn-200" } }];
  msgs = [{ kind: "user", turn_id: "turn-0" }, { kind: "user", turn_id: "turn-200" }];
  under = "turn-0"; c.cur = "";
  T.syncSessTurnCur(c);
  assert.equal(c.cur, "turn-200", "at the end: the last message");
  // Just after a jump the end left low: the message jumped to, till the chat scrolls.
  c.jumped = { id: "turn-0", st: 400 };
  T.syncSessTurnCur(c);
  assert.equal(c.cur, "turn-0", "the message jumped to");
  end.scrollTop = 380; under = "turn-200";
  T.syncSessTurnCur(c);
  assert.ok(c.cur === "turn-200" && c.jumped === null, "scrolled: the reading line decides again");

  // Sub-agents: a card of their own (12i), told at each draw; its cards in the chat open them while it has any.
  const s = mk();
  s.ovURL = "/api/panes/w1%3Ap1/overview";
  s.thread = { _msgs: [{ kind: "user", turn_id: "turn-0" }], classList: cls() };
  s.ov = { v: "1", turns: [{ id: "turn-0", at: 0, text: "hi" }] };
  T.renderSessOverview(s);
  assert.ok(s.cmds.hidden && s.subs === "" && !s.thread.classList.contains("has-subagents"), "none of either");
  const running = { id: "a1", name: "Fix the bug", type: "general-purpose", status: "running", background: true, started_at: 1, call: "tool:b1", turn: "turn-0", at: 0 };
  const done = { id: "a2", name: "Map the parser", type: "Explore", status: "done" };
  s.ov = { v: "2", kind: "claude", turns: s.ov.turns, subagents: [running, done] };
  s.ovV = "2";
  s.list.innerHTML = "as it was"; s.list.scrollTop = 7;
  T.renderSessOverview(s);
  assert.ok(s.subs === "a1" && s.thread.classList.contains("has-subagents") && s.meta.textContent === "1" && s.cmds.hidden);
  assert.ok(s.list.innerHTML === "as it was" && s.list.scrollTop === 7, "my messages the same: their list stays as I scrolled it");
  // A log that has ended: one never finished is not said to run.
  s.ovDone = true; s.listSig = "";
  T.renderSessOverview(s);
  assert.equal(s.subs, "");
  s.ovDone = false; s.listSig = "";
  // One that ended badly stands out till my next message.
  const failed = { ...done, status: "error", changed_at: 50 };
  assert.ok(ctx.sessStandsOut({ ov: { turns: [{ started_at: 50 }] } }, failed)
    && !ctx.sessStandsOut({ ov: { turns: [{ started_at: 51 }] } }, failed) && !ctx.sessStandsOut({ ov: {} }, { ...failed, status: "stopped" }));

  // A row opens it read-only in the worker drawer, read from its own URL beside the card's overview.
  s.ov = { v: "2", kind: "claude", turns: s.ov.turns, subagents: [running, done] }; s.ovV = "2";
  T.openSessSub(s, "a1");
  const op = opened.pop();
  assert.ok(op.archiveOnly && op.histId.startsWith("sub:") && op.title === "Fix the bug" && !op.worker && !op.paneId);
  const tg = sub(op.histId);
  assert.ok(tg.url === "/api/panes/w1%3Ap1/subagent?sub=a1" && tg.kind === "claude" && tg.session === "a1" && tg.sub === running && tg.card === s);
  s.ovURL = "/api/transcript/overview?kind=codex&session=s";
  const times = s.drawn;
  T.openSessSub(s, "a2");
  assert.equal(sub(opened.pop().histId).url, "/api/transcript/subagent?kind=codex&session=s&sub=a2");
  assert.ok(read.join() === "a1,a2" && s.drawn === times + 1, "read: its row says so at once");
  assert.equal(sub(op.histId), null, "one at a time");

  // While one runs it is read again, the chat idle or not; the drawer showing it follows it there, and
  // reads it once more as it settles; scrolled up in the drawer, I am left to read.
  s.ovURL = "/api/panes/w1%3Ap1/overview";
  T.openSessSub(s, "a1");
  const key = opened.pop().histId, reloads = [];
  assert.equal(T.sessSubOpen(s), null, "no drawer open");
  Object.assign(ctx, { activeWorkerKey: key, wdHistId: key, wdThreadEl: { _trackedAtBottom: true },
    syncWorkerDrawerMeta() {}, loadWdHistory: (t) => { reloads.push(t.sub.status); } });
  calls.length = 0;
  ctx.api = async () => ({ v: "2", same: true });
  await T.fetchSessOverview(s);
  assert.ok(calls.join() === "timer" && reloads.join() === "running");
  assert.ok(T.sessSubOpen(s).id === "a1" && T.sessSubOpen(mk()) === null);
  s.ovTimer = 0; calls.length = 0;
  ctx.wdThreadEl._trackedAtBottom = false;
  await T.fetchSessOverview(s);
  assert.ok(calls.join() === "timer" && reloads.length === 1, "scrolled up there: not read again");
  s.ovTimer = 0; calls.length = 0;
  ctx.api = async () => ({ v: "4", kind: "claude", turns: [], subagents: [{ ...running, status: "done" }, done] });
  await T.fetchSessOverview(s);
  assert.ok(calls.length === 0 && reloads.join() === "running,done", "settled: read once more, then no longer watched (a draw reads again)");
  assert.equal(s.subs, "");

  // A read of the drawer slower than the card's: one at a time, the ones asked meanwhile run once after it.
  await new Promise((r) => setImmediate(r));
  const slowReads = [];
  ctx.loadWdHistory = () => new Promise((r) => slowReads.push(r));
  ctx.wdThreadEl._trackedAtBottom = true;
  s.ov = { ...s.ov, subagents: [running, done] };
  const tgt = ctx.sessSubTargets.get(key);
  tgt.sub = running;
  for (let i = 0; i < 5; i++) T.syncSessSubDrawer(s);
  assert.equal(slowReads.length, 1, "one read on its way");
  slowReads[0]();
  await new Promise((r) => setImmediate(r));
  assert.equal(slowReads.length, 2, "then one more for those asked meanwhile");
  slowReads[1]();
  await new Promise((r) => setImmediate(r));
  assert.equal(slowReads.length, 2, "and no more");

  // Finished with no notice in the chat (a meta marked finished, a child's own log): its call stops running there.
  const callMsg = { kind: "tool", step_id: "tool:b1", status: "running" }, other = { kind: "tool", step_id: "tool:x", status: "running" };
  const redrawn = [];
  ctx.threadMsgs = () => [callMsg, other];
  s.thread._grp = { n: 2 };
  s.thread._redraw = () => redrawn.push(1);
  s.ov = { v: "5", kind: "claude", turns: [], subagents: [{ ...running, status: "error" }] }; s.ovV = "5";
  T.renderSessOverview(s);
  assert.ok(callMsg.status === "error" && callMsg.error && other.status === "running" && s.thread._grp === null, "its call settled, grouped anew");
  await new Promise((r) => setImmediate(r));
  assert.equal(redrawn.length, 1, "and drawn again");
  ctx.threadMsgs = () => [];

  // Leaving the chat stops its reads: none waiting, and one on its way never lands.
  s.ovTimer = 7;
  let landOv;
  ctx.api = () => new Promise((r) => { landOv = r; });
  const leaving = T.fetchSessOverview(s);
  ctx.sessCards = [s];
  T.dropSessJumps();
  assert.equal(s.ovTimer, 0);
  calls.length = 0;
  landOv({ v: "6", kind: "claude", turns: [], subagents: [running] });
  await leaving;
  assert.ok(s.ovV === "5" && calls.length === 0, "dropped, and no read again");

  // A call finished before its message came (the list read first, a snapshot, a page of earlier ones, a run's
  // steps opened): settled as it comes in, the list unchanged.
  const late = { kind: "tool", step_id: "tool:b1", status: "running" }, inRun = { kind: "tool", step_id: "tool:b1", status: "running" };
  T.renderSessOverview(s);
  const sigNow = s.listSig;
  ctx.threadMsgs = () => [late];
  s.thread._workSteps = new Map([["blk", [inRun]], ["pending", null]]);
  redrawn.length = 0;
  T.renderSessOverview(s);
  assert.equal(s.listSig, sigNow, "the list as it was");
  assert.ok(late.status === "error" && inRun.status === "error", "its call settled where it now is");
  await new Promise((r) => setImmediate(r));
  assert.equal(redrawn.length, 1);
  T.renderSessOverview(s);
  await new Promise((r) => setImmediate(r));
  assert.equal(redrawn.length, 1, "nothing left to settle: no draw again");
  ctx.threadMsgs = () => [];
  s.thread._workSteps = null;

  // Opened again once its status changed: another read, never the page cached while it ran.
  s.ovURL = "/api/panes/w1%3Ap1/overview";
  s.ov = { v: "7", kind: "claude", turns: [], subagents: [running] };
  T.openSessSub(s, "a1");
  const whileRunning = opened.pop().histId;
  s.ov = { v: "8", kind: "claude", turns: [], subagents: [{ ...running, status: "done" }] };
  T.openSessSub(s, "a1");
  assert.notEqual(opened.pop().histId, whileRunning);

  // An outside session's list ends as its listing does: not read again, its running ones not said to run,
  // and once it goes on again, read again.
  let liveNow = false;
  ctx.api = async () => ({ v: "7", same: true });
  T.openSessCard(s, "/api/external/x1/overview", () => !liveNow);
  await new Promise((r) => setImmediate(r));
  s.ov = { v: "7", kind: "claude", turns: [], subagents: [running] }; s.ovV = "7"; s.listSig = "";
  calls.length = 0;
  T.pokeSessOverview(s);
  T.renderSessOverview(s);
  assert.ok(calls.length === 0 && s.subs === "", "ended: no read again, none said to run");
  liveNow = true;
  T.renderSessOverview(s);
  T.pokeSessOverview(s);
  assert.ok(calls.join() === "timer" && s.subs === "a1", "going on again: read again, said to run");
  s.ovTimer = 0;

  // Its listing landing after it opened, or changing: the card says so and, going on, reads again.
  const liveReads = [], metaSynced = [];
  ctx.api = async (u) => { liveReads.push(u); return { v: "7", same: true }; };
  ctx.syncWorkerDrawerMeta = () => metaSynced.push(1);
  ctx.activeWorkerKey = null;
  liveNow = false;
  s.endedSeen = undefined;
  T.syncSessCardEnded(s);
  liveReads.length = 0;
  liveNow = true;
  T.syncSessCardEnded(s);
  await new Promise((r) => setImmediate(r));
  assert.ok(liveReads.length === 1 && s.subs === "a1", "going on: read again, its running one marked");
  T.syncSessCardEnded(s);
  assert.equal(liveReads.length, 1, "unchanged: nothing more");
  liveNow = false;
  T.syncSessCardEnded(s);
  assert.ok(liveReads.length === 1 && s.subs === "", "ended: no running mark, no read");

  // The card's reads, one scheduler (a fake clock): what each read finds decides the one poll that follows.
  {
    const saveSet = ctx.setTimeout, saveClear = ctx.clearTimeout, timers = new Map();
    let now = 0, nextId = 1, reads = 0, answers = [];
    ctx.setTimeout = (fn, ms) => { timers.set(nextId, { fn, at: now + ms, ms }); return nextId++; };
    ctx.clearTimeout = (id) => { timers.delete(id); };
    const pend = () => [...timers.values()].map((x) => x.ms).join();
    const flush = () => new Promise((r) => setImmediate(r));
    const tick = async (ms) => { now += ms; for (const [id, x] of [...timers]) if (x.at <= now) { timers.delete(id); x.fn(); } await flush(); };
    const fail = (status, transient = false) => Object.assign(new Error("e"), { status, transient });
    ctx.api = () => { reads++; const a = answers.shift(); return a instanceof Error ? Promise.reject(a) : Promise.resolve(a); };
    const fresh = () => { const c = mk(); c.thread = { _msgs: [], classList: cls() }; c.root.id = "q"; return c; };
    const ok = (subs = [running]) => ({ v: String(++nextId), turns: [], subagents: subs });
    const open = async (c, url, done, ...as) => { answers = as; T.openSessCard(c, url, done); await flush(); };
    let c = fresh();
    for (const [what, run] of [
      ["a read that lands while one runs: again in 2 s", async () => {
        await open(c, "/api/panes/q1/overview", false, ok());
        assert.ok(pend() === "2000" && c.ovState === "polling");
      }],
      ["one that lands on an ended session with nothing running: idle", async () => {
        c = fresh();
        await open(c, "/api/external/q2/overview", () => true, ok([done]));
        assert.ok(pend() === "" && c.ovState === "idle");
      }],
      ["one that lands on a live chat with nothing running: idle; a draw then reads once", async () => {
        c = fresh();
        await open(c, "/api/panes/q2b/overview", false, ok([done]));
        assert.ok(pend() === "" && c.ovState === "idle");
        const before = reads;
        answers = [ok([done])];
        T.pokeSessOverview(c);
        assert.equal(pend(), "2000");
        await tick(2000);
        assert.ok(reads === before + 1 && pend() === "" && c.ovState === "idle", "read once, then idle again");
      }],
      ["one that fails for a while: 4, 8, 16, 30, 30 s, then 2 s once one lands", async () => {
        c = fresh();
        await open(c, "/api/panes/q3/overview", false, fail(503, true));
        for (const want of ["4000", "8000", "16000", "30000", "30000"]) {
          assert.equal(pend(), want);
          answers = [fail(503, true)];
          await tick(Number(want));
        }
        answers = [ok()];
        await tick(30000);
        assert.equal(pend(), "2000");
      }],
      ["(1) a gateway's 401 is one that fails for a while, never the end of it", async () => {
        c = fresh();
        await open(c, "/api/panes/q4/overview", false, fail(401, true));
        assert.ok(pend() === "4000" && c.ovState === "polling");
      }],
      ["(2) logged out (a 401 no gateway's): paused; no draw, list update or queued read reads till it opens again", async () => {
        c = fresh();
        let live = false;
        await open(c, "/api/external/q5/overview", () => !live, fail(401));
        assert.ok(pend() === "" && c.ovState === "paused");
        const before = reads;
        T.pokeSessOverview(c); live = true; T.syncSessCardEnded(c); await T.fetchSessOverview(c); await tick(60000);
        assert.equal(reads, before, "nothing reads");
        await open(c, c.ovURL, () => !live, ok());
        assert.ok(reads === before + 1 && pend() === "2000", "opened again: read, watched on");
      }],
      ["410: gone, nothing pending, nothing reads", async () => {
        c = fresh();
        await open(c, "/api/panes/q6/overview", false, fail(410));
        const before = reads;
        T.pokeSessOverview(c); await tick(60000);
        assert.ok(c.ovState === "gone" && pend() === "" && reads === before);
      }],
      ["no agent in the pane yet, as one just launched starts: a draw reads again, one meanwhile too", async () => {
        const starting = () => Object.assign(fail(404), { code: "pane_agent_gone" });
        c = fresh();
        await open(c, "/api/panes/q6b/overview", false, starting());
        assert.ok(c.ovState === "idle" && pend() === "" && c.root.hidden, "no poll of its own");
        T.pokeSessOverview(c);
        answers = [starting()];
        const reading = tick(2000);
        T.pokeSessOverview(c); // drawn with that read on its way
        await reading;
        assert.equal(pend(), "2000");
        answers = [ok()];
        await tick(2000);
        assert.ok(c.ov && !c.root.hidden && c.ovState === "polling", "listed once it is up");
      }],
      ["(3) another log starts its own backoff", async () => {
        c = fresh();
        await open(c, "/api/panes/q7a/overview", false, fail(503, true));
        for (let i = 0; i < 4; i++) { answers = [fail(503, true)]; await tick(30000); }
        assert.equal(pend(), "30000");
        await open(c, "/api/panes/q7b/overview", false, fail(503, true));
        assert.equal(pend(), "4000", "B's first retry, not A's 30 s");
      }],
      ["(4) an outside session ending drops the retry already waiting", async () => {
        c = fresh();
        let live = true;
        await open(c, "/api/external/q8/overview", () => !live, fail(503, true));
        assert.equal(pend(), "4000");
        live = false;
        T.syncSessCardEnded(c);
        const before = reads;
        await tick(10000);
        assert.ok(pend() === "" && reads === before);
      }],
      ["an outside session ending while its first read is on its way, which fails: no retry, no list or not", async () => {
        c = fresh();
        let live = true, land;
        ctx.api = () => { reads++; return new Promise((res, rej) => { land = { res, rej }; }); };
        T.openSessCard(c, "/api/external/q11/overview", () => !live);
        live = false;
        T.syncSessCardEnded(c);
        land.rej(fail(503, true));
        await flush();
        const before = reads;
        await tick(90000);
        assert.ok(pend() === "" && reads === before && !c.ov);
        ctx.api = () => { reads++; const a = answers.shift(); return a instanceof Error ? Promise.reject(a) : Promise.resolve(a); };
      }],
      ["an outside session ending while a read is on its way: what it finds starts nothing more", async () => {
        for (const answer of [ok(), fail(503, true)]) {
          c = fresh();
          let live = true;
          await open(c, "/api/external/q10/overview", () => !live, ok());
          timers.clear();
          let land;
          ctx.api = () => { reads++; return new Promise((res, rej) => { land = { res, rej }; }); };
          const reading = T.fetchSessOverview(c);
          live = false;
          T.syncSessCardEnded(c);
          if (answer instanceof Error) land.rej(answer); else land.res(answer);
          await reading; await flush();
          assert.equal(pend(), "", "nothing scheduled after " + (answer instanceof Error ? "a failure" : "a good read"));
          ctx.api = () => { reads++; const a = answers.shift(); return a instanceof Error ? Promise.reject(a) : Promise.resolve(a); };
        }
      }],
      ["a draw during a read: one read queued, at once after a good one, after the backoff after a failed one", async () => {
        c = fresh();
        await open(c, "/api/panes/q9/overview", false, ok());
        let land;
        ctx.api = () => { reads++; return new Promise((res, rej) => { land = { res, rej }; }); };
        const before = reads;
        const reading = T.fetchSessOverview(c);
        T.pokeSessOverview(c); T.pokeSessOverview(c);
        land.res(ok());
        await reading; await flush();
        assert.equal(reads, before + 2, "one queued read, run at once");
        land.res(ok()); await flush();
        const again = T.fetchSessOverview(c);
        T.pokeSessOverview(c);
        land.rej(fail(503, true));
        await again; await flush();
        assert.ok(reads === before + 3 && pend() === "4000", "after a failure: only after the backoff");
        ctx.api = () => { reads++; const a = answers.shift(); return a instanceof Error ? Promise.reject(a) : Promise.resolve(a); };
      }],
    ]) {
      timers.clear(); // each case its own card: none of the last one's polls
      try { await run(); } catch (e) { e.message = what + ": " + e.message; throw e; }
    }
    ctx.setTimeout = saveSet; ctx.clearTimeout = saveClear;
  }


  // Switching outside sessions: each card's ended state is its own session's, so one going live is read.
  {
    let liveA = true, liveB = false, readsAB = 0;
    ctx.api = async () => { readsAB++; return { v: "1", same: true }; };
    T.openSessCard(s, "/api/external/a/overview", () => !liveA);
    T.openSessCard(s, "/api/external/b/overview", () => !liveB);
    await new Promise((r) => setImmediate(r));
    readsAB = 0;
    liveB = true;
    T.syncSessCardEnded(s);
    await new Promise((r) => setImmediate(r));
    assert.equal(readsAB, 1, "B going live: read again");
    s.ovTimer = 0;
  }

  // Resumed, a background sub-agent's call runs again; finished again, it is done again.
  {
    const callAgain = { kind: "tool", step_id: "tool:b1", status: "done" }, fg = { kind: "tool", step_id: "tool:f1", status: "interrupted" };
    ctx.threadMsgs = () => [callAgain, fg];
    const resumedRow = { ...running, status: "running", started_at: 1, changed_at: 1797868980000 };
    s.ov = { v: "11", kind: "claude", turns: [], subagents: [resumedRow, { id: "f", name: "fg", status: "running", call: "tool:f1" }] }; s.ovV = "11";
    s.listSig = "";
    T.renderSessOverview(s);
    assert.ok(callAgain.status === "running" && fg.status === "interrupted", "resumed: its call runs again (a foreground one never)");
    s.ov = { v: "12", kind: "claude", turns: [], subagents: [{ ...resumedRow, status: "done" }] }; s.ovV = "12";
    T.renderSessOverview(s);
    assert.equal(callAgain.status, "done");
    ctx.threadMsgs = () => [];
  }

  // A message to a sub-agent the card lists: "继续 <its name>", opening it read-only.
  {
    const rows = [{ id: "ab1", name: "Fix it", status: "done" }];
    const step = T.buildTlStep({ msg: { kind: "tool", name: "SendMessage", step_id: "tool:s2", to: "ab1", status: "done" } }, { id: "turn-0", status: "done" }, 0, true, {}, { subRows: rows });
    assert.ok(step.verb === "继续" && step.target === "Fix it" && step.openSubId === "ab1" && !step.hasDetail);
    const byName = T.buildTlStep({ msg: { kind: "tool", name: "SendMessage", step_id: "tool:s3", to: "Fix it" } }, { id: "turn-0", status: "done" }, 0, true, {}, { subRows: rows });
    assert.equal(byName.openSubId, "ab1", "addressed by its name");
    // How the message itself went shows as any call's: failed, or still on its way.
    const failed = T.buildTlStep({ msg: { kind: "tool", name: "SendMessage", step_id: "tool:s5", to: "ab1", status: "error" } }, { id: "turn-0", status: "done" }, 0, true, {}, { subRows: rows });
    assert.ok(failed.verb === "继续" && failed.error && failed.badge?.tone === "err" && failed.openSubId === "ab1", "failed: said so");
    const sending = T.buildTlStep({ msg: { kind: "tool", name: "SendMessage", step_id: "tool:s6", to: "ab1", status: "running" } }, { id: "turn-0", status: "active" }, 0, true, {}, { subRows: rows });
    assert.ok(sending.running && sending.verb === "继续", "on its way: running");
    const html = T.renderTlStep(step, { openStepIds: new Set(), copyPayloads: new Map() });
    assert.match(html, /^<div class="tl-step is-static is-tool is-open-sub" data-step-id="tool:s2" data-open-sub-id="ab1" role="button" tabindex="0">[^]*<span class="tl-verb">继续<\/span><span class="tl-target">Fix it<\/span>/);
    // Its click opens it.
    const on = {};
    const box = vm.createContext({ $: () => null, scroller: () => ({ addEventListener() {} }), syncSessTurnCurSoon() {}, ResizeObserver: undefined,
      jumpToSessTurn() {}, mountGraph() {}, openSessSub: (card, id) => box.opened.push(id), openSessRunning: () => box.opened.push("running"), opened: [] });
    vm.runInContext(extractFn("mountSessCard") + ";globalThis.__mount = mountSessCard;", box);
    box.__mount({ innerHTML: "", querySelector: () => ({ addEventListener() {} }), parentElement: null }, { closest() {}, addEventListener: (t, fn) => { on[t] = fn; } });
    const click = (sel, dataset) => on.click({ target: { closest: (s) => (s.includes(sel) ? { dataset } : null) }, preventDefault() {} });
    click("[data-open-sub-id]", { openSubId: "ab1" });
    click("[data-running]", {});
    assert.deepEqual(box.opened, ["ab1", "running"]);
  }

  // Background commands, under my messages: those running and those failed since my last message, then the rest behind
  // a row that says how many. Each says how long it has run, its exit code, or when it ended; its tip, the rest.
  {
    const cmd = (id, status, more = {}) => ({ id, description: "Run " + id, command: "go " + id, status, started_at: 1000, changed_at: 61000, ...more });
    const cmds = [cmd("brun12", "running", { changed_at: 1000 }), cmd("bok123", "done", { exit: 0 }), cmd("bfail1", "error", { exit: 2 }), cmd("bstop1", "stopped", { description: "" })];
    s.ovURL = "/api/panes/w1%3Ap1/overview";
    s.ov = { v: "c1", kind: "claude", turns: [], subagents: [running], commands: cmds }; s.ovV = "c1"; s.listSig = "";
    T.renderSessOverview(s);
    assert.ok(!s.cmds.hidden && s.cmdsLabel.textContent === "后台命令" && s.cmdsMeta.textContent === "4");
    const ids = () => [...s.cmdsList.innerHTML.matchAll(/data-cmd="(\w+)"/g)].map((m) => m[1]).join();
    assert.ok(ids() === "brun12,bfail1" && s.cmdsList.innerHTML.includes('aria-expanded="false"><span class="sc-cmd-name">2 条已结束</span>'), ids());
    assert.match(s.cmdsList.innerHTML, /class="sc-cmd is-running" data-cmd="brun12" title="Run brun12\n运行中\ngo brun12" aria-label="Run brun12，运行中"><span class="sc-cmd-name">Run brun12<\/span><time class="sc-cmd-when" data-since="1000"><\/time><svg/);
    assert.match(s.cmdsList.innerHTML, /data-cmd="bfail1" title="Run bfail1\n失败 · exit 2 · 60s\ngo bfail1"[^>]*><span class="sc-cmd-name">Run bfail1<\/span><span class="sc-cmd-when">exit 2<\/span>/);
    const drawn = s.cmdsList.innerHTML;
    ctx.renderSessCmds(s);
    assert.equal(s.cmdsList.innerHTML, drawn, "the same a while later: read every 2 s, the rows under the pointer stay");
    s.open.cmds = true;
    ctx.renderSessCmds(s);
    assert.equal(ids(), "brun12,bfail1,bok123,bstop1");
    assert.match(s.cmdsList.innerHTML, /data-cmd="bstop1"[^>]*><span class="sc-cmd-name">go bstop1<\/span><span class="sc-cmd-when">03:25</, "no description: its command");
    s.open = {};
    s.ov = { ...s.ov, v: "c2", turns: [{ id: "turn-0", at: 0, started_at: 62000, text: "next" }] }; s.ovV = "c2";
    T.renderSessOverview(s);
    assert.ok(ids() === "brun12" && s.cmdsList.innerHTML.includes("3 条已结束，1 条失败"), "a failure from before my last message is counted, no more");
    s.ov = { ...s.ov, v: "c3", commands: cmds.slice(0, 2) }; s.ovV = "c3";
    T.renderSessOverview(s);
    assert.ok(ids() === "brun12,bok123" && !s.cmdsList.innerHTML.includes("sc-fold"), "one alone is its own row");
    s.ovDone = s.open.cmds = true; s.listSig = "";
    T.renderSessOverview(s);
    assert.ok(!s.cmdsList.innerHTML.includes("data-since") && s.cmdsList.innerHTML.includes('is-over" data-cmd="brun12"'), "a log that has ended: not said to run");
    s.ovDone = s.open.cmds = false;
    // A command row opens the drawer on its own page, as plain text: what it runs, the end of its output.
    s.ov = { ...s.ov, v: "c4", commands: cmds }; s.ovV = "c4";
    const reads = read.length;
    T.openSessSub(s, "bfail1", "cmd");
    assert.equal(read.length, reads, "no answer to read there");
    const ck = opened.pop().histId, ct = sub(ck);
    assert.ok(ck.startsWith("cmd:") && ct.cmd.id === "bfail1" && !ct.sub && ct.url === "/api/panes/w1%3Ap1/subagent?task=bfail1");
    // What the chat says still runs: several, all of them here, lit up; where the card is not shown, or for one alone, that one.
    const lit = { classList: cls(), offsetWidth: 0, scrollIntoView() { this.inView = true; } };
    s.rail.querySelectorAll = () => [lit];
    s.root.getClientRects = () => [1];
    T.openSessRunning(s);
    assert.ok(s.open.live && lit.inView && lit.classList.contains("is-called") && !opened.length);
    s.rail.querySelectorAll = () => [];
    s.root.getClientRects = () => [];
    T.openSessRunning(s);
    assert.ok(opened.pop().histId.startsWith("sub:"));
    s.ov = { ...s.ov, v: "c5", subagents: [] }; s.ovV = "c5";
    s.root.getClientRects = () => [1];
    T.openSessRunning(s);
    assert.ok(opened.pop().histId.includes(":brun12:"));
    const shown = { innerHTML: "", _cmdShown: "", scrollTop: 0 };
    Object.assign(ctx, { activeWorkerKey: ck, wdHistId: ck, wdThreadEl: shown, resetWdChatStateOnly() {},
      scroller: () => ({ scrollHeight: 100, scrollTop: 0, clientHeight: 50 }),
      api: async (u) => ({ command: "go test ./...\n  -run X", output: "FAIL <x>\n", truncated: true }) });
    await T.loadSessCmd(ct);
    assert.ok(shown.innerHTML.includes('<pre class="wd-cmd-line">go test ./...\n  -run X</pre>') && shown.innerHTML.includes("仅显示末尾")
      && shown.innerHTML.includes('<pre class="wd-cmd-out">FAIL &#60;x&#62;\n</pre>') && Array.isArray(shown._msgs), "plain text, escaped");
    ctx.activeWorkerKey = null; ctx.wdHistId = ""; ctx.scroller = () => ({ getBoundingClientRect: () => ({ height: 0 }) });
  }

  // Resumed and done again between two reads: same status, a later time; the drawer reads it again.
  {
    const rd = [];
    const card6 = mk();
    card6.ov = { subagents: [{ id: "a6", status: "done", changed_at: 100 }] };
    const t6 = { id: "sub:6", sub: card6.ov.subagents[0], card: card6 };
    ctx.sessSubTargets.set("sub:6", t6);
    Object.assign(ctx, { activeWorkerKey: "sub:6", wdHistId: "sub:6", wdThreadEl: { _trackedAtBottom: false }, syncWorkerDrawerMeta() {},
      loadWdHistory: () => { rd.push(1); return Promise.resolve(); } });
    card6.ov = { subagents: [{ id: "a6", status: "done", changed_at: 200 }] };
    T.syncSessSubDrawer(card6);
    assert.equal(rd.length, 1, "its time moved: read again");
    await new Promise((r) => setImmediate(r));
    T.syncSessSubDrawer(card6);
    assert.equal(rd.length, 1, "unchanged: not");
    ctx.sessSubTargets.delete("sub:6");
  }
  // A command's drawer: a read landing after a later one changes nothing.
  {
    const lands = [], shown = { innerHTML: "", scrollTop: 0 };
    const t7 = { id: "cmd:7", cmd: { id: "b7" }, url: "/x?task=b7" };
    Object.assign(ctx, { activeWorkerKey: "cmd:7", wdHistId: "cmd:7", wdThreadEl: shown, resetWdChatStateOnly() {},
      scroller: () => ({ scrollHeight: 10, scrollTop: 0, clientHeight: 10 }), api: () => new Promise((r) => lands.push(r)) });
    const first = T.loadSessCmd(t7), second = T.loadSessCmd(t7);
    lands[1]({ command: "c", output: "final\n" });
    await second;
    lands[0]({ command: "c", output: "older\n" });
    await first;
    assert.ok(shown.innerHTML.includes("final") && !shown.innerHTML.includes("older"), "the latest read stands");
    ctx.activeWorkerKey = null; ctx.wdHistId = ""; ctx.scroller = () => ({ getBoundingClientRect: () => ({ height: 0 }) });
  }

  // A sub-agent's first read, as the drawer opens, goes one at a time with the reads after it.
  const firstReads = [];
  ctx.loadWdHistory = (t, w, o) => new Promise((r) => firstReads.push({ o, r }));
  const tFirst = { id: "sub:first", sub: running };
  ctx.activeWorkerKey = "x"; ctx.wdHistId = "sub:first";
  T.refreshSessSubDrawer(tFirst, { preserve: false });
  T.refreshSessSubDrawer(tFirst);
  assert.ok(firstReads.length === 1 && firstReads[0].o.preserve === false && firstReads[0].o._subRead, "the opening read, as asked");
  firstReads[0].r();
  await new Promise((r) => setImmediate(r));
  assert.ok(firstReads.length === 2 && firstReads[1].o.preserve === true && firstReads[1].o._fresh, "then the one asked meanwhile, its log read, never the page just kept");
  firstReads[1].r();
  await new Promise((r) => setImmediate(r));

  // The drawer's run: a sub-agent's tail runs while its card's log goes on, never once that log ended.
  ctx.resolveWorkerContext = () => ({ past: { sub: { status: "running" }, card: { ovDone: false } } });
  assert.ok(T.workerLiveCtx().isLiveWorking && !T.workerLiveCtx().isEnded);
  ctx.resolveWorkerContext = () => ({ past: { sub: { status: "running" }, card: { ovDone: true } } });
  assert.ok(T.workerLiveCtx().isEnded && !T.workerLiveCtx().isLiveWorking);
})().then(() => {
  // Wiring: both chats get a card; draws, resets, fallbacks and pane switches drive it.
  assert.match(src, /mountSessCard\(\$\("#d-card"\), \$\("#thread"\)\), mountSessCard\(\$\("#x-card"\), \$\("#x-thread"\)\)/);
  // Scrolling by hand drops a jump on its way: a wheel up or down, a touch, a scroll key; not a sideways wheel.
  {
    const on = {};
    const sc = { addEventListener: (t, fn) => { on[t] = fn; } };
    const box = vm.createContext({ $: () => null, scroller: () => sc, syncSessTurnCurSoon() {}, ResizeObserver: undefined, jumpToSessTurn() {}, mountGraph() {} });
    vm.runInContext(extractFn("mountSessCard") + ";globalThis.__mount = mountSessCard;", box);
    const q = (s) => ({ addEventListener() {} });
    const card = box.__mount({ innerHTML: "", querySelector: q, parentElement: null }, { closest() {} });
    const before = card.jumpSeq;
    on.wheel({ deltaX: 80, deltaY: 0 }); on.keydown({ key: "a" });
    assert.equal(card.jumpSeq, before, "a sideways wheel or a letter keeps the jump");
    on.wheel({ deltaY: -40 }); on.touchmove({}); on.keydown({ key: "PageUp" }); on.pointerdown({});
    assert.equal(card.jumpSeq, before + 4);
  }
  // Back to the bottom: the main chat's button in both chats, there while the chat is off its end; a click goes there
  // and drops a jump on its way.
  {
    const sc = { addEventListener() {}, scrollHeight: 1000, clientHeight: 400, scrollTop: 600 }, stuck = [], frames = [];
    const badge = {}, rolls = [];
    const btn = { hidden: true, addEventListener: (t, fn) => { btn[t] = fn; }, querySelector: () => badge, setAttribute: (k, v) => btn[k] = v };
    const box = vm.createContext({ $: () => null, scroller: () => sc, ResizeObserver: undefined, jumpToSessTurn() {}, syncSessTurnCur() {}, mountGraph() {},
      tx: (k, zh, vars) => zh.replace("{n}", vars?.n), rollCounterSlot: (el, n, animate) => { rolls.push([n, animate]); el.textContent = n; },
      nearBottom: () => sc.scrollHeight - sc.scrollTop - sc.clientHeight < 80, setSuperJumpVisible: (b, show) => { b.hidden = !show; },
      stick: (el, was) => stuck.push([el, was]), requestAnimationFrame: (fn) => frames.push(fn) });
    vm.runInContext(["mountSessCard", "syncChatJump", "syncSessTurnCurSoon", "samePatchMsg"].map(extractFn).join("\n") + ";globalThis.__t = { mountSessCard, syncSessTurnCurSoon };", box);
    const th = { closest() {} };
    const card = box.__t.mountSessCard({ innerHTML: "", querySelector: () => ({ addEventListener() {} }), parentElement: { parentElement: { querySelector: (s) => (s.includes(".chat-jump") ? btn : null) } } }, th);
    const at = (top) => { sc.scrollTop = top; box.__t.syncSessTurnCurSoon(card); frames.pop()(); return !btn.hidden; };
    assert.deepEqual([at(600), at(100), at(560), at(0)], [false, true, false, true]);
    th._base = 20;
    th._msgs = [{ kind: "user" }];
    at(0);
    assert.equal(badge.hidden, true, "the first draw establishes a baseline");
    th._older = [{ kind: "assistant" }];
    th._msgs.push({ kind: "thought" }, { kind: "tool" }, { kind: "assistant", text: "a" });
    at(0);
    assert.equal(badge.textContent, "1", "only the reply counts");
    th._msgs.at(-1).text += "b";
    at(0);
    assert.equal(badge.textContent, "1", "a streamed chunk stays in one message");
    th._base++;
    th._msgs.shift();
    const reply = started_at => ({ kind: "assistant", turn_id: "turn-7", started_at, text: "another reply" });
    th._msgs.push(reply(101));
    at(0);
    assert.deepEqual(rolls.slice(-2), [["1", true], ["2", true]], "a sliding live window keeps the count and rolls once per change");
    assert.match(btn["aria-label"], /2/);
    const reconnect = list => { th._base = 0; th._msgs = list.map(m => ({ ...m })); at(0); return badge.textContent; };
    assert.equal(reconnect([...th._msgs, reply(102)]), "3", "a reconnect renumbers the window and brings a new reply");
    assert.equal(reconnect(th._msgs), "3", "a replay of the same window adds nothing");
    assert.equal(reconnect([...th._msgs.slice(1), reply(103)]), "4", "a new tail can have the same base and length");
    assert.equal(reconnect([...th._older, ...th._msgs]), "4", "older lines arriving with a replay do not count");
    assert.equal(reconnect([reply(200), reply(201)]), "4", "no overlap keeps the badge and starts a new baseline");
    assert.equal(reconnect([...th._msgs, reply(202)]), "5");
    btn.click();
    assert.ok(stuck.length === 1 && stuck[0][0] === th && stuck[0][1] === true && card.jumpSeq === 1);
    at(600);
    assert.ok(badge.hidden && !badge.textContent, "returning to the end clears the badge");
    th._streamFollowBottom = true;
    sc.scrollHeight += 168;
    th._msgs.push(reply(203));
    assert.ok(!at(600) && badge.hidden, "a reply drawing before smooth follow catches up never flashes unread");
    th._streamFollowBottom = false;
    assert.ok(at(0) && badge.hidden, "stopping follow leaves the new baseline in place");
    for (const [id, next] of [["d-jump", '<div class="live" id="live"'], ["x-jump", '<form class="composer" id="x-composer"']]) {
      assert.match(html, new RegExp('<div class="chat-jump"><button type="button" class="super-jump" id="' + id + '"[^\\n]* hidden>[^\\n]*</button></div>\\n *' + next));
    }
  }
  const draw = extractFn("drawThread");
  assert.match(extractFn("resetChat"), /clearSessCard\(sessCardOf\(th\)\);/);
  assert.match(extractFn("renderStartupPlaceholder"), /^  function \w+\([^)]*\) \{\n    if \(!el\) return;\n    setSessCardRaw\(sessCardOf\(el\), false\);/, "a startup note keeps the card: the same pane, the same log, an agent's");
  assert.match(extractFn("renderPlainShellFallback"), /^  function \w+\([^)]*\) \{\n    if \(!el\) return;\n    setSessCardRaw\(sessCardOf\(el\), true\);/);
  const paneChat = extractFn("openChat");
  assert.match(paneChat, /const pages = \{ url: paneURL\(id, "earlier"\) \+ "\?", work: paneURL\(id, "work"\) \+ "\?" \};\n    const before = c => pages\.url \+ "before=" \+ c;\n    const bindPages = \(\) => resetEarlier\(th, before, cacheKey, \{ \.\.\.pages, run: reading \}\);/);
  assert.match(paneChat, /bindPages\(\);\n      openSessCard\(sessCardOf\(th\), paneURL\(id, "overview"\)\);\n    \};\n    openPages\([^\n]+\);\n[^\n]*\n[^\n]*\n    if \(!th\._msgs[^\n]*primeThread/, "paging and overview belong to the run before its cache can draw");
  const openExt = extractFn("openExt"), openHist = extractFn("openHist");
  assert.match(openExt, /clearSessCard\(sessCardOf\(el\)\);[^\n]*\n    openSessCard\(sessCardOf\(el\), \x60\/api\/external\/\$\{encodeURIComponent\(id\)\}\/overview\x60, \(\) => !ext\.find\(\(x\) => x\.id === id\)\?\.live\);[^\n]*\n    primeThread/, "an outside session's list ends as its listing says it does");
  assert.match(openHist, /clearSessCard\(sessCardOf\(el\)\);\n    openSessCard\(sessCardOf\(el\), ""\);\n    primeThread/);
  assert.match(openHist, /if \(h\.machine\) q\.set\("machine", h\.machine\);\n    openSessCard\(sessCardOf\(el\), \x60\/api\/transcript\/overview\?\$\{q\}\x60, true\);\n    const g = new URLSearchParams\(q\);\n    g\.set\("grouped", "1"\); g\.set\("tail", "1"\);[^\n]*\n    try \{\n      \/\/[^\n]*\n      const pending = readTranscript\(g, \{ signal: read\.signal \}\);\n      renderHistHead\(hid, ref\);\n      const r = await pending;/, "both reads start for this record before the header and its pickers");
  assert.match(src, /\n    if \(prevView === "pane" \|\| prevView === "ext"\) dropSessJumps\(\);[^\n]*\n    if \(view === "ext" && \(next !== "ext" \|\| id !== extCur\)\) \{ clearSessionHead\("x"\); closeExt\(\); \}\n    if \(view === "pane" && \(next !== "pane" \|\| id !== current\)\) \{ clearSessionHead\("d"\);/, "leaving a chat drops its jumps and header state, boot routing again does not");
  assert.match(extractFn("loadEarlierPage"), /const r = await api\(el\._earlierURL\(cursor\) \+ \(opts\?\.from != null \? "&from=" \+ opts\.from : ""\), \{ signal: ahead\?\.signal \}\);/, "a jump on an older Hub still uses its from/before protocol");
  assert.match(draw, /const sessCard = sessCardOf\(el\);\n    if \(sessCard\) \{\n      setSessCardRaw\(sessCard, false\);\n      renderSessOverview\(sessCard, msgs\);\n      pokeSessOverview\(sessCard\);\n      syncSessTurnCurSoon\(sessCard\);[^\n]*\n    \}\n    if \(!msgs\.length\) \{/, "every draw, an empty one too: the card back, its rows, read again");
  assert.match(openHist, /\} catch \(err\) \{\n      if \(mine\(\)\) \{[^\n]*\n[^\n]*\n        openSessCard\(sessCardOf\(el\), ""\);/, "no list beside a log that failed to read");
  assert.match(src, /for \(const c of sessCards\) renderSessOverview\(c\);/, "a language switch repaints the cards");
  // The worker drawer reads a session card's sub-agent as an archived record of its own, from its own URL.
  assert.match(extractFn("resolveWorkerContextFor"), /getHistIndex\(\)\.byId\.get\(histHint\) \|\| \(sessSubTargets\.get\(histHint\) \|\| null\)/);
  assert.match(extractFn("fetchWdTranscript"), /\(target\.url \? api\(target\.url, \{ signal \}\) : readTranscript\(q, \{ hub, signal \}\)\)/);
  assert.match(src, /resetEarlier\(wdThreadEl, \(c\) => target\.url \? \x60\$\{target\.url\}&before=\$\{c\}\x60 : /, "and pages back the same way");
  assert.match(src, /wdLocateCallBtn\?\.addEventListener\("click", \(\) => jumpToSessCall\(resolveWorkerContext\(\)\.past\)\);/);
  assert.match(html, /<button type="button" class="icon-btn sd-act-btn" id="wd-locate-call" hidden /);
  assert.ok(!/sub\.card/.test(extractFn("syncWorkerDrawerMeta")) && (extractFn("syncWorkerDrawerMeta").match(/sessEnded\(past\.card\)/g) || []).length >= 2, "ended is the target's card's");
  assert.match(extractFn("loadWdHistory"), /if \(fetchedAt && \(performance\.now\(\) - fetchedAt\) < 3000 && !opts\._fresh\) return;/, "a read again skips the page just kept");
  assert.match(extractFn("showSessionList"), /if \(view === "ext"\) syncSessCardEnded\(sessCardOf\(\$\("#x-thread"\)\)\);/, "the outside list landing tells the shown session's card");
  assert.match(extractFn("loadWdHistory"), /^  async function loadWdHistory\(past, supW, opts = \{\}\) \{\n    if \(!wdThreadEl\) return;\n    if \(\(past\?\.sub \|\| past\?\.cmd\) && !opts\._subRead\) return refreshSessSubDrawer\(past, opts\);[^\n]*\n    if \(past\?\.cmd\) return loadSessCmd\(past\);/, "a sub-agent's every read, its first too, one at a time");
  // A message to a sub-agent named once its card lists it: the draw's signature knows the names, and a step
  // patched in place takes the way to open it.
  assert.match(extractFn("buildThreadSigContext"), /\(opts\.subRows \|\| \[\]\)\.map\(\(s\) => s\.id \+ "=" \+ s\.name\)\.join\(","\)/);
  assert.match(src, /curEl\.className = nextEl\.className;\n          for \(const a of \["data-open-sub-id", "role", "tabindex"\]\)/);
  // A background sub-agent's card runs past its turn; every sub-agent card can open it.
  assert.match(extractFn("buildTlStep"), /const bgRunning = v\.isSubagent && m\.status === "running" && !isEnded && !error && !interrupted;\n    const running = bgRunning \|\| /);
  assert.match(extractFn("renderTlStep"), /step\.subagent \? \x60<button type="button" class="copy-mini tl-open-sub" data-open-sub="\$\{esc\(step\.id\)\}">/);
  assert.ok(!/renderExtHead\(false\);[^\n]*_redraw/.test(src), "without redrawing a chat whose messages an older computer never kept");
  assert.match(css, /\.sess-card \.sc-title \{ flex: none;[^}]*\}\n[\s\S]*?\.sess-card \.sc-list \{\n[^}]*flex: 0 1 auto; min-height: 0;[^}]*overflow-y: auto;/, "the heading stays and a long list scrolls");
  assert.match(src, /if \(paneChanged\) \{\n          \$\("#log"\)\.textContent = "";\n          \/\/ [^\n]*\n          resetChat\(\);\n          if \(m === "chat"\) \{/);
  assert.match(extractFn("syncWorkerTodoUI"), /paintTodos\(wdTodosState,/);
  // Every write to the notebook preference marks #app.notes-off.
  assert.match(extractFn("persistSidePanePref"), /markNotesOff\(\);/);
  assert.equal(src.match(/\bsidePanePref = /g).length, 3, "the declaration (marked once loaded), persistSidePanePref and the return below");
  assert.match(src, /if \(sidePanePref !== targetTab\) \{ sidePanePref = targetTab; markNotesOff\(\); \}/);
  for (const [id, view] of [["x-card", "v-ext"], ["d-card", "detail"]]) {
    assert.match(html, new RegExp('<section class="view[^"]*" id="' + view + '"[\\s\\S]*?<div class="sess-rail">\\n        <aside class="sess-card" id="' + id + '" data-i18n-aria="sess.cardAria" aria-label="本次会话" hidden></aside>\\n        <section class="sess-card sess-subs" data-i18n-aria="sess.subs" aria-label="子 agent" hidden></section>\\n      </div>\\n    </section>'));
  }
  for (const k of ["sess.cardAria", "sess.turns", "sess.empty", "sess.turnNotLoaded", "tl.verbContinue", "sess.cmdsOver", "sess.cmdsOverBad", "sess.cmds", "sess.cmdFailed", "sess.cmdTail", "sess.subs", "sess.subRunningSt", "sess.subDone", "sess.subBackground", "sess.subLocate", "tl.openSub"]) {
    assert.equal(i18n.split('"' + k + '":').length - 1, 2, k + " in zh and en");
  }

  // Layout: all three chats share the wide block's shift (rounded the same way); a personal chat folds the
  // main chat's translate into its padding, and its card shows only where the chat makes room for it.
  const wideAt = css.indexOf("@media (min-width: 1280px) and (hover: hover) and (pointer: fine) {\n  #v-calico, #detail, #v-ext {");
  assert.ok(wideAt >= 0, "the wide block defines the shift for every chat");
  const wide = css.slice(wideAt);
  const els = "#detail :is\\(#thread, #pane-echo, #d-run, #live, #composer, \\.chat-jump\\),\n {2,4}#v-ext :is\\(#x-thread, #x-working, #x-composer, \\.ext-bar, \\.chat-jump\\)";
  assert.match(wide, new RegExp(els + " \\{\n    --side-w:"));
  assert.match(wide, new RegExp(els + " \\{\n      --notes-shift: round\\(nearest,"));
  assert.match(wide, /\.app\.side-collapsed:not\(\.is-side-closing\) #v-ext :is\(#x-thread, #x-working, #x-composer, \.ext-bar, \.chat-jump\) \{\n    --side-w: 54px;/);
  const on = ".app:not(.has-drawer, .notes-off) ";
  const rule = (sel) => { const i = wide.indexOf(on + sel + " {\n"); assert.ok(i >= 0, sel); return wide.slice(i, wide.indexOf("}", i)); };
  assert.match(rule(":is(#detail.chat-mode :is(#thread, #pane-echo, #d-run, #live), #v-ext :is(#x-thread, #x-working, .ext-bar))"), /padding-left: calc\(max\(20px, \(100% - var\(--col\)\) \/ 2\) \+ var\(--notes-shift\)\);\n    padding-right: calc\(max\(20px, \(100% - var\(--col\)\) \/ 2, var\(--notes-safe-right\) - var\(--notes-shift-abs\)\) - var\(--notes-shift\)\);/);
  assert.match(rule(":is(#detail.chat-mode #composer, #v-ext #x-composer)"), /padding-left: calc\(max\(12px, \(100% - var\(--col\) - 24px\) \/ 2, 16px \+ var\(--notes-shift-abs\)\) \+ var\(--notes-shift\)\);\n    padding-right: calc\(max\(12px, \(100% - var\(--col\) - 24px\) \/ 2, var\(--notes-safe-right\) - var\(--notes-shift-abs\)\) - var\(--notes-shift\)\);/);
  assert.ok(wide.includes(on + ":is(#detail.chat-mode, #v-ext) > .sess-rail { display: flex; }"));
  assert.match(css, /\n\.sess-rail \{\n  display: none;/);
  finished = true;
}).catch((e) => { console.error(e); process.exit(1); });
`
	if out, err := runNodeScript(t, ".", script, tmpJS); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
