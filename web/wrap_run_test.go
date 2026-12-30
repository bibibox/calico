package web

import "testing"

// An end-of-turn box answers the conversation it came from alone, by the real
// path from the stream to the click: not from the messages kept for the pane
// before its stream's first patch is drawn, nor once the pane is listed under
// another run and the stream has yet to follow; it can still be closed. The
// next conversation's box answers, whichever of the list and the stream moved
// first. A worker's and an outside session's answer as ever. The turn's list
// goes with its end, last told by the pane's status, and the proposals, drawn
// with the messages of the stream that brought them, with their transcript.
func TestWrapUpAnswersItsOwnRun(t *testing.T) {
	t.Parallel()
	code := projJSCut(t, "11-chat-feed.js", "  const chatFeeds = ", "") +
		projJSCut(t, "12b-agent-chat-stream.js", "  function resetChat(", "  // Next-line suggestion") +
		projJSCut(t, "12b-agent-chat-stream.js", "  function openChat(", "  // Threads on a .viewer.chatbg") +
		projJSCut(t, "12b-agent-chat-stream.js", "  function samePatchMsg(", "  const earlierCursor") +
		projJSCut(t, "12b-agent-chat-stream.js", "  const threadCache = ", "  document.addEventListener(\"click\", async") +
		projJSCut(t, "12b-agent-chat-stream.js", "  // An end-of-turn button answers by", "") +
		projJSCut(t, "12f-turn-dock.js", "  const TURN_PLAN_TOOL", "") +
		projJSCut(t, "13-worker-timeline.js", "  function renderTurnAsk(", "  // Pane chat (#thread) time")
	if out, err := runNodeScript(t, "", `
const assert = require("node:assert/strict"), vm = require("node:vm");
const PANE = "w1:p1", GONE = "会话已经变了，这条消息没有发送", WAIT = "暂时读不到会话记录，正在等待实时连接…";
const els = {}, saved = {}, streams = [], frames = [], did = [];
const el = (id) => (els[id] ||= { id: id.slice(1), hidden: true, parts: {}, querySelector(s) { return (this.parts[s] ||= {}); }, addEventListener() {} });
const th = el("#thread"), composer = el("#composer");
Object.defineProperty(th, "innerHTML", { set() { th.cards = []; } });
Object.assign(composer, { hidden: false, _sendText: (t) => did.push("send " + t) });
const pane = { pane_id: PANE, sid: "s1", binding: "b1" };
let live = { isEnded: false }, click;
const c = { console, lastLive: null, setTimeout, clearTimeout, navigator: { platform: "" }, state: {}, sidOf: v => v?.sid || "", view: "pane", current: PANE, wdPaneId: "w5:p1", stream: null, streamRetryTimer: 0, paneQueues: new Map(), $: el,
  ncPending: new Map(),
  openChatPlace: (el, key) => { el._placeKey = key; el._expandedPromptKeys = null; },
  document: { hidden: false, addEventListener: (t, f) => { if (t === "click") click = f; } },
  requestAnimationFrame: (f) => frames.push(f), cancelAnimationFrame: () => { frames.length = 0; }, routeReq: () => ({}), esClosedState: () => 2,
  openES: (url) => { const es = { url, on: {}, readyState: 1, addEventListener(t, f) { this.on[t] = f; }, close() { this.readyState = 2; } }; streams.push(es); return es; },
  esc: (x) => String(x ?? ""), tx: (k, zh) => zh, tlHash32: String, actsOf: () => ({}), curMode: () => "chat", find: (id) => (id === PANE ? pane : { pane_id: id }), asSent: (v) => ({ ...v }), title: () => "",
  isShell: () => false, isCalicoOwned: () => false, resolveThreadLiveContext: () => live, liveTurnOpen: (l) => !!l.isLiveWorking, paneURL: (id, rest) => id + "/" + rest,
  parseWorkerTodoMsg: () => ({ done: 1, total: 1, items: [{ title: "a", status: "done" }] }), curLang: () => "zh", hashField: String, turnMemo: () => ({}), store: { get: (k, d) => saved[k] ?? d, set: (k, v) => { saved[k] = v; } },
  paneSuggester: () => Object.assign(() => {}, { turn() {} }), earlierCursor: () => 0,
  toast: (m) => did.push(m), askUser: async () => { did.push("ask"); return false; }, closeLiveSession: (o) => did.push("close " + o.pane.binding),
  sendMessageToPane: async (id, text) => { did.push(id + " " + text); }, wdRun: () => null,
  drawThread(msgs, box) {
    box._sig = "drawn";
    box._grp = { list: msgs, turns: [] };
    box.beside = c.turnCards(box, [{ id: "all", rawItems: msgs.map((msg) => ({ msg })) }], msgs, live);
    box._tlTurns = msgs.flatMap((m, index) => (m.name === "wrap_up" ? [{ id: m.turn_id, wrap: { msg: m, index } }] : []));
    box.cards = box._tlTurns.map(({ id, wrap }) => ({ id, html: c.wrapClosed(wrap.msg) ? "" : c.renderTurnAsk(wrap.msg, msgs, wrap.index, box, live) }));
  } };
for (const f of ["clearStartupFallback", "stopTlLiveTicker", "cancelBriefAutoCollapse", "clearDetailLive", "clearSessCard", "sessCardOf", "openSessCard", "cancelThreadStreamPacer", "stopStreamBottomFollow",
  "cancelThreadScrollPin", "clearEarlierLoadTimers", "resetEarlier", "ncShowOpening", "drawPaneEcho", "syncPaneEcho", "clearCtxUsage", "drawCtxUsage", "paneInputEl", "drawLive", "setEchoStatus", "setEchoCan",
  "syncStartupStatus", "renderSide", "setText", "landOnReply"]) c[f] = () => {};
vm.createContext(c);
vm.runInContext(process.argv[1], c);
Object.assign(c, { paneLiveCtx: () => live, syncPlan() {} });

const user = (id) => ({ kind: "user", turn_id: id, text: "go" });
const turn = (id) => [user(id), { kind: "ask", name: "wrap_up", turn_id: id, started_at: 5, text: "接着做吗？", actions: [{ label: "继续" }, { action: "commit" }, { action: "archive" }] }];
const send = (type, data = {}) => streams.at(-1).on[type]({ data: JSON.stringify(data) });
const frame = () => { for (const f of frames.splice(0)) f(); };
const arrive = (msgs) => send("patch", { base: 0, from: 0, msgs });
const patch = (msgs) => { arrive(msgs); frame(); };
const reopen = () => { c.leaveChatFeed(th); c.resetChat(); c.openChat(PANE); };
const clickOn = (data, up) => { const b = { dataset: data, closest: (s) => up[s] || (s.includes("[data-act=" + data.act + "]") ? b : null) }; click({ target: b }); };
const section = { querySelector: () => composer }, card = { querySelectorAll: () => [] };
// A button of the box on screen, as drawn.
const press = (what) => {
  const shown = th.cards.find((x) => x.html.includes(what));
  assert.ok(shown, "on screen: " + what);
  const tag = shown.html.match(/<button[^>]*>/g).find((x) => x.includes(what));
  clickOn(Object.fromEntries([...tag.matchAll(/data-(\w+)="([^"]*)"/g)].map((m) => [m[1], m[2]])),
    { ".thread": th, ".turn": { dataset: { turnId: shown.id } }, ".ask-card": card, "section.view": section });
};
const all = () => { for (const x of ['data-act="ask-reply"', 'data-app="commit"', 'data-app="archive"']) press(x); return did.splice(0); };
const works = () => ["send 继续", "ask", "close " + pane.binding];
const closes = (why) => {
  press('data-act="wrap-close"');
  assert.deepEqual([th.cards.length, th.cards[0].html, did.splice(0)], [1, "", []], why + ": it can still be closed, the chat stays");
  saved.closedWraps = [];
  th._redraw(); // open again for what follows
};

c.openChat(PANE);
arrive(turn("old"));
pane.binding = "b1-new";
frame();
assert.deepEqual(all(), [WAIT, WAIT, WAIT], "the list changed between patch and first paint");
assert.equal(streams.length, 2, "read the new conversation once");
patch(turn("t1"));
assert.deepEqual(all(), works());

// Opened again: the kept messages show at once and answer nothing till the stream's own are drawn.
reopen();
assert.equal(th.cards.length, 1);
assert.deepEqual(all(), [WAIT, WAIT, WAIT], "kept messages");
closes("kept messages");
arrive(turn("t1"));
assert.deepEqual(all(), [WAIT, WAIT, WAIT], "a patch in, the kept ones still on screen");
frame();
assert.deepEqual(all(), works(), "drawn from the stream");

// The list first (its row rewritten in place), the stream with nothing of the new conversation yet.
pane.binding = "b2";
pane.sid = "s2";
th._expandedPromptKeys = new Set(["old"]);
closes("another run");
const before = streams.length;
assert.deepEqual(all(), [GONE, WAIT, WAIT], "another run");
assert.equal(streams.length, before + 1, "read again, once");
th._redraw();
assert.deepEqual(all(), [WAIT, WAIT, WAIT], "drawing the old messages again changes nothing");
assert.equal(th._placeKey, "s1", "old messages still belong to the first conversation");
patch(turn("t2"));
assert.deepEqual([th._placeKey, th._expandedPromptKeys], ["s2", null], "the next conversation owns its own place");
assert.deepEqual(all(), works(), "the new conversation's own box");

// The list first, then the stream's reset.
pane.binding = "b3";
send("reset");
assert.equal(th.cards.length, 0);
patch(turn("t3"));
assert.deepEqual(all(), works(), "list, then stream");

// The stream first: the list follows while the turn runs, and its box answers at the first press.
send("reset");
patch([user("t4")]);
pane.binding = "b4";
const was = streams.length;
patch(turn("t4"));
assert.equal(streams.length, was + 1);
assert.deepEqual(all(), [WAIT, WAIT, WAIT], "whose they are is being read");
patch(turn("t4"));
assert.deepEqual([all(), streams.length], [works(), was + 1], "stream, then list");
// The list follows only after the last patch: the press reads it again, the next one answers.
send("reset");
patch(turn("t5"));
pane.binding = "b5";
press('data-act="ask-reply"');
patch(turn("t5"));
assert.deepEqual([did.splice(0), all()], [[GONE], works()], "never shut for good");

// Other views: as ever.
pane.binding = "b6";
clickOn({ act: "ask-reply", text: "继续" }, { ".thread": { id: "x-thread" }, "section.view": section });
clickOn({ act: "ask-reply", text: "继续" }, { ".thread": { id: "wd-thread" }, "#worker-drawer": {} });
assert.deepEqual(did.splice(0), ["send 继续", "w5:p1 继续"], "an outside session's, a worker's");

// The turn's list: the stream says idle before the pane does.
const planned = [user("t6"), { kind: "tool", name: "mcp__ccd_turn__update_plan", turn_id: "t6", detail: "[x] a" }];
const beside = () => [!!th.beside.plan, th.beside.tasks.size];
reopen();
live = { isEnded: false, isLiveWorking: true };
patch(planned);
send("live", { status: "idle" });
assert.deepEqual(beside(), [true, 0], "the pane still works");
live = { isEnded: false };
th._redraw(); // as the header does once the pane's status moves (redrawOnLiveChange)
assert.deepEqual(beside(), [false, 0], "over");

// The proposals: with the messages on their way, at once when none are, and gone as told.
live = { isEnded: false, isLiveWorking: true };
const task = [{ id: "a", title: "修测试", state: "open" }];
reopen();
send("tasks", task);
assert.deepEqual(beside(), [true, 0], "kept messages of the run the pane is on: their plan at once");
pane.binding = "b7";
reopen();
send("tasks", task);
assert.deepEqual(beside(), [false, 0], "another run's get neither");
patch(planned);
pane.binding = "";
reopen();
patch(planned);
reopen();
send("tasks", task);
assert.deepEqual(beside(), [false, 0], "nor do those of a run without a name");
pane.binding = "b8";
reopen();
patch(planned);
reopen();
assert.deepEqual(beside(), [true, 0]);
send("reset");
send("tasks", task);
assert.deepEqual(beside(), [false, 0], "nor another transcript's");
reopen();
send("tasks", task);
assert.deepEqual(beside(), [false, 0], "nor once opened again before a patch");
arrive(planned);
frame();
assert.deepEqual(beside(), [true, 1]);
send("tasks", []);
assert.deepEqual(beside(), [true, 0]);
send("tasks", task);
assert.deepEqual(beside(), [true, 1]);

// Another transcript before any patch: its messages stay for now, its list and proposals go.
patch([...planned, ...turn("t7")]);
c.leaveChatFeed(th);
c.openChat(PANE);
assert.deepEqual(beside(), [false, 1], "back on the same chat, drawn as it was");
send("reset");
assert.deepEqual([beside(), th.cards.length], [[false, 0], 1]);
live = { isEnded: false };
assert.deepEqual(all(), [WAIT, WAIT, WAIT]);
`, code); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
