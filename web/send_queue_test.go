package web

import "testing"

// sendQueueHarness is the open session's composer as 20 binds it, with the queue's module, in node: sendKey, busy
// (its session at work), mode and answer set the scene; calls are its commands, echoes what the chat's end shows.
func sendQueueHarness(t *testing.T) string {
	return `
const assert = require("node:assert/strict");
let timers = [], sendKey = "enter", mode = "chat", acts = { queue: true, insert: true, send: "prompt" }, answer = async () => ({ ok: true }), view = "pane", current = "p1", paneComposer, op = 0;
const row = { sid: "s1", binding: "b1", pane_id: "p1", status: "working", is_agent: true, get actions() { return acts; } };
const setTimeout = (fn, ms) => { const t = { fn, ms }; timers.push(t); return t; }, clearTimeout = (t) => { timers = timers.filter((x) => x !== t); };
const performance = { now: () => 0 }, document = { hidden: false, addEventListener() {}, activeElement: null }, Event = class {}, navigator = {}, prefersReducedMotion = () => true, launchingPanes = new Set();
const tx = (k, s, p) => s.replace(/\{(\w+)\}/g, (_, n) => p?.[n] ?? ""), esc = (s) => String(s), prefs = { sendKey: () => sendKey }, store = { get: () => sendKey };
const canonSid = (k) => k, grow = () => {}, seedUploadedThumbs = () => {}, renderReplyNotes = () => {}, mountFeed = () => {}, playFeed = () => {}, feedTyped = () => {}, resetCompositionGuard = () => {};
const insertPastedText = (input, s) => { input.value += s; }, markdownNewlineEdit = () => null, toasts = [], toast = (m) => toasts.push(m), sessionDrafts = { map: new Map(), live: new Map() };
const classes = () => { const s = new Set(); return { add: (c) => s.add(c), remove: (c) => s.delete(c), contains: (c) => s.has(c), toggle: (c, on) => on ? s.add(c) : s.delete(c) }; };
const el = () => ({ on: {}, dataset: {}, classList: classes(), addEventListener(t, f) { (this.on[t] ||= []).push(f); }, fire(t, e = {}) { const ev = { preventDefault() { this.defaultPrevented = true; }, button: 0, clientX: 0, clientY: 0, ...e }; for (const f of this.on[t] || []) f(ev); return ev; } });
const form = el(), btn = el(), paneInput = Object.assign(el(), { value: "", setSelectionRange() {} });
const $ = (s) => ({ "#composer": form, ".send": btn, "#d-stop": { hidden: true } })[s] || null, bindFiles = () => {};
form.requestSubmit = () => form.fire("submit");
const find = (id) => (id === "p1" ? row : null), actsOf = (v) => v?.actions || {}, paneCmd = (v) => ({ target: v.pane_id }), paneSid = () => "s1", curMode = () => mode, asSent = (v) => v, liveWorkerOf = () => null;
const newOpId = () => "op" + ++op, withSessionIDs = (t, f) => f(t), isShell = () => false, askUser = async () => { asked++; return true; }, isLaunchStub = () => false, queueSendTitle = () => "";
const calls = [], echoes = [], paneEchoes = new Map(), threadMsgs = () => [], echoWords = (s) => s, ECHO_CLOCK_SKEW_MS = 0, restored = [], returnUnsentTo = () => (r) => restored.push(r);
let asked = 0;
const sessionCommand = (c, action, input, id) => { calls.push([action, input.op || "", input.text ?? input.id]); return answer(action, input, id); };
const echoPaneSend = (id, text, send) => { echoes.push(text); return send(); };
const parseUserParts = (t) => ({ bodyRaw: t.split("\n附件：")[0], imgs: [], files: t.includes("附件") ? ["f"] : [], videos: [] }), splitUserAttachmentBlock = (t) => ({ body: t, paths: [], suffix: "" }), sentFile = (p) => p;
` + cutJS(t, "20-input-menus-boot.js", "  async function promptAgentPane(", "  const sendKeys = ") +
		cutJS(t, "20-input-menus-boot.js", "  function trackIME(", "  // Newline edit") +
		cutJS(t, "20-input-menus-boot.js", "  function bindComposer(", "  // Composers edit in CodeMirror") +
		cutJS(t, "12j-send-queue.js", "  const sendqBox = ", "  function sendqOpenMenu(") +
		cutJS(t, "20-input-menus-boot.js", "  paneComposer = bindComposer(", "  // A stop that comes up under") + `
const settle = async () => { for (let i = 0; i < 9; i++) await new Promise((r) => setImmediate(r)); };
const type = (s) => { paneInput.value = s; paneInput.fire("input"); };
const press = async (s, e) => { type(s); paneInput.fire("keydown", { key: "Enter", shiftKey: false, ctrlKey: false, metaKey: false, altKey: false, ...e }); await settle(); const left = paneInput.value; type(""); return left; };
const run = (f) => f().catch((e) => { console.error(e); process.exit(1); });
`
}

// The send key hands a message to the Hub to queue, from the chat only; the other one, or a long press, inserts it into
// the round. At rest both do what they always have.
func TestSendQueueKeys(t *testing.T) {
	t.Parallel()
	script := sendQueueHarness(t) + `
run(async () => {
  await press("a", {}); await press("b", { ctrlKey: true });
  assert.deepEqual(calls.splice(0), [["queue", "add", "a"], ["prompt", "", "b"]], "at work: Enter queues, Ctrl+Enter inserts");
  assert.deepEqual(echoes.splice(0), ["a", "b"], "what goes out shows at the end of the chat");
  assert.equal(await press("c", { shiftKey: true, metaKey: true }), "c\n", "with Shift it is a new line, as ever");
  sendKey = "mod";
  await press("e", { metaKey: true }); await press("f", { metaKey: true, shiftKey: true });
  assert.deepEqual(calls.splice(0), [["queue", "add", "e"], ["prompt", "", "f"]], "sending by the other key, Shift inserts");
  assert.equal(await press("g", {}), "g", "and Enter is the browser's own new line");
  sendKey = "enter";

  type("held"); btn.fire("pointerdown"); timers.find((t) => t.ms === 500).fn(); btn.fire("pointerup"); await settle();
  assert.ok(btn.fire("click").defaultPrevented, "the release sends nothing more");
  assert.deepEqual(calls.splice(0), [["prompt", "", "held"]]);
  timers = [];
  type("tapped"); btn.fire("pointerdown"); btn.fire("pointermove", { clientY: 40 });
  assert.equal(timers.filter((t) => t.ms === 500).length, 0, "a finger that moves off holds nothing");
  btn.fire("pointerdown"); btn.fire("pointerup");
  assert.equal(timers.filter((t) => t.ms === 500).length, 0, "nor does a tap");
  assert.ok(!btn.fire("click").defaultPrevented);
  // With the keyboard up the button sends on touchend, but for a finger that held it.
  document.activeElement = paneInput;
  const touch = [{ identifier: 1, clientX: 0, clientY: 0 }], lift = () => { btn.fire("touchend", { changedTouches: touch }); };
  type("thumb"); btn.fire("pointerdown"); btn.fire("touchstart", { touches: touch }); timers.find((t) => t.ms === 500).fn(); type("next"); await settle(); lift(); await settle();
  assert.deepEqual([calls.splice(0), paneInput.value], [[["prompt", "", "thumb"]], "next"], "what I typed since is not sent by the release");
  btn.fire("pointerdown"); btn.fire("pointerup"); btn.fire("touchstart", { touches: touch }); lift(); await settle();
  assert.deepEqual(calls.splice(0), [["queue", "add", "next"]]);
  document.activeElement = null;

  for (const text of ["/compact", "/codex:rescue fix it", "! ls"]) await press(text, {});
  assert.deepEqual(calls.splice(0).map((c) => c[0]), ["prompt", "prompt", "prompt"], "a command never waits");
  await press("/data/x 看看", {});
  assert.deepEqual(calls.splice(0), [["queue", "add", "/data/x 看看"]], "a path is none");
  mode = "screen"; await press("t", {});
  assert.deepEqual(calls.splice(0), [["prompt", "", "t"]], "a terminal's view has no queue to show it in");
  mode = "chat"; acts = { send: "prompt" }; await press("w", {});
  assert.deepEqual(calls.splice(0), [["prompt", "", "w"]], "nor has a session whose Hub keeps none");
  acts = { queue: true, insert: true, send: "prompt" }; row.status = "done"; echoes.length = 0;
  assert.equal(await press("d", { metaKey: true }), "d\n", "at rest there is nothing to insert into");
  answer = async (a, i) => ({ ok: true, queued: i.id, queue: { items: [{ id: i.id, text: i.text }] } });
  await press("r", {});
  assert.deepEqual([calls.splice(0), echoes, row.queue.items[0].text], [[["queue", "add", "r"]], ["r"], "r"], "at rest as listed, the Hub knew better");
});
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// A message is in the queue or in the draft, never lost and never both.
func TestSendQueueKeepsText(t *testing.T) {
	t.Parallel()
	script := sendQueueHarness(t) + `
run(async () => {
  const open = [];
  answer = () => new Promise((ok, no) => { open.push({ ok, no }); });
  type("甲"); form.requestSubmit(); await settle(); type("快"); form.requestSubmit(); await settle();
  assert.deepEqual([paneInput.value, sendqAdds.get("p1").map((a) => a.text), calls.length], ["", ["甲", "快"], 1], "on their way they show in the queue, and go in one after another");
  open.shift().ok({ ok: true, queued: "op1", queue: { items: [{ id: "op1", text: "甲" }] } }); await settle();
  assert.deepEqual([calls.splice(0).map((c) => c[2]), sendqAdds.get("p1").length, row.queue.items.length], [["甲", "快"], 1, 1], "the first is the Hub's, the next on its way");
  type("写到一半"); open.shift().no(Object.assign(new Error("full"), { status: 409, code: "queue_full" })); await settle();
  assert.deepEqual([paneInput.value, sendqAdds.size], ["快\n写到一半", 0], "one refused is back ahead of what I am writing");
  type("");

  answer = async () => { throw Object.assign(new Error("offline"), { transient: true }); };
  type("乙"); form.requestSubmit(); await settle();
  assert.equal(paneInput.value, "乙", "no answer: back in the draft");
  sendqFound([{ id: "op3", text: "乙" }]);
  assert.equal(paneInput.value, "", "the Hub had it after all: the draft goes");
  type("戊"); form.requestSubmit(); await settle(); form._files = [{ path: "/a" }]; toasts.length = 0;
  sendqFound([{ id: "op4", text: "戊" }]);
  assert.deepEqual([paneInput.value, form._files.length, toasts.length], ["戊", 1, 1], "nor does one I added a file to");
  form._files = []; type("");
  answer = async (a, i, id) => { row.queue = { items: [{ id, text: i.text }] }; throw Object.assign(new Error("offline"), { transient: true }); };
  type("己"); form.requestSubmit(); await settle();
  assert.deepEqual([paneInput.value, sendqLost.size], ["", 0], "a state told of it before the request failed: it is queued");
  row.queue = { items: [{ id: "op1", text: "甲" }] };
  answer = async () => { throw Object.assign(new Error("offline"), { transient: true }); };
  type("丙"); form.requestSubmit(); await settle(); type("丙，改过"); toasts.length = 0;
  sendqFound([{ id: "op6", text: "丙" }]);
  assert.deepEqual([paneInput.value, toasts.length], ["丙，改过", 1], "one edited since stays, and I am told");
  type("");

  answer = async () => { throw new Error("cut off"); };
  await sendqTake("op1", true);
  assert.equal(paneInput.value, "甲", "nobody can say whether it was taken back: its text is kept");
  type("");
  answer = async () => { throw Object.assign(new Error("gone"), { status: 409, code: "not_queued" }); };
  await sendqTake("op1", true);
  assert.equal(paneInput.value, "", "the Hub's own no");
  answer = async () => ({ ok: true, text: "甲", queue: null });
  await sendqTake("op1", true);
  assert.deepEqual([paneInput.value, row.queue], ["甲", undefined]);

  // Sent ahead of the others: what the stopped round had not taken leaves the chat; text in the terminal's box is asked about.
  restored.length = 0; asked = 0;
  answer = async (a, i) => { if (!i.clear) throw Object.assign(new Error("half a line"), { status: 409, code: "input_pending" }); return { ok: true, queue: null, requeued: ["乙"] }; };
  row.queue = { items: [{ id: "x", text: "x" }] };
  assert.equal(await sendqSend("now", "x"), true);
  assert.deepEqual([asked, restored.filter(Boolean).map((r) => r.requeued)], [1, [["乙"]]]);
});
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Moves show at once and reach the Hub in turn; the page ends on the order the Hub has.
func TestSendQueueMoves(t *testing.T) {
	t.Parallel()
	script := sendQueueHarness(t) + cutJS(t, "12j-send-queue.js", "  // before: the message it goes ahead of", "  sendqBox?.addEventListener(\"click\"") + `
run(async () => {
  const order = () => row.queue.items.map((it) => it.id).join("");
  let hub = "1234", fails = false;
  const queue = () => ({ items: [...hub].map((id) => ({ id, text: id })) });
  answer = async (a, { id, before }) => {
    await new Promise((r) => setImmediate(r));
    if (fails) throw new Error("502");
    const rest = [...hub].filter((x) => x !== id);
    rest.splice(before ? rest.indexOf(before) : rest.length, 0, id);
    hub = rest.join("");
    return { ok: true, queue: queue() };
  };
  row.queue = queue();
  const seen = [];
  for (const before of ["3", "2", "1"]) { sendqMove("4", before); seen.push(order()); }
  for (let i = 0; i < 6; i++) { await new Promise((r) => setImmediate(r)); seen.push(order()); }
  assert.deepEqual([[...new Set(seen)], hub], [["1243", "1423", "4123"], "4123"], "no answer of an earlier move shows over a later one");
  sendqMove("4", ""); await settle();
  assert.deepEqual([order(), hub], ["1234", "1234"], "last");
  fails = true; toasts.length = 0; sendqMove("1", "3"); assert.equal(order(), "2134"); await settle();
  assert.deepEqual([order(), toasts.length, sendqMoving.size], ["1234", 1, 0], "refused: as the Hub has it");
});
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// What a queue shows and offers.
func TestSendQueueRows(t *testing.T) {
	t.Parallel()
	script := sendQueueHarness(t) + `
const v = { sid: "s", binding: "b", status: "working", actions: { queue: true, insert: true } }, rest = { ...v, status: "done" };
const says = (view, q) => sendqHTML(view, q, q.items).replace(/<button[^>]*?(data-q-[a-z]+)[^>]*>/g, "[$1]").replace(/<[^>]+>/g, "").replace(/\s+/g, " ");
const two = [{ id: "1", text: "一\n附件：\n/a" }, { id: "2", text: "二" }];
assert.equal(says(v, { items: two }), "排队 2 条本轮结束后依次发送[data-q-grip][data-q-edit]一1 个附件[data-q-insert]插入[data-q-more][data-q-grip][data-q-edit]二[data-q-insert]插入[data-q-more]");
assert.ok(!says({ ...v, actions: { queue: true } }, { items: two }).includes("插入"), "an agent that takes none into a round");
assert.ok(says(rest, { items: two, paused: "stopped" }).startsWith("排队 2 条已暂停：这一轮被停止了[data-q-resume]继续"));
assert.ok(says(rest, { items: two, paused: "stopped" }).includes("[data-q-now]发送"), "one can go by itself");
assert.ok(!says(rest, { items: two }).includes("data-q-now"), "between two rounds the next goes anyway");
const unsure = says(rest, { items: [{ id: "1", text: "一", state: "unsure" }], paused: "unsure" });
assert.ok(unsure.includes("未确认送达[data-q-more]") && !unsure.includes("resume") && !unsure.includes("data-q-now"), "one that may have gone is only checked: " + unsure);
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// A linked Hub's sessions queue there, if it says it can.
func TestPeerQueueActions(t *testing.T) {
	t.Parallel()
	script := `
const assert = require("node:assert/strict"), ROUTER = "calico";
` + cutJS(t, "00b-session-commands.js", "  function peerCommand(", "      case \"close\": return") + "    }\n  }\n" + cutJS(t, "01-auth-state-notify.js", "  const PEER_ECHO_RE = ", "  function tagState(") + `
const has = (o) => { const a = peerActions("pane", { is_agent: true, kind: "claude", session: "x", ...o }); return [!!a.queue, !!a.insert]; };
const own = { read: true, terminal: true, interrupt: true, approve: true, send: "prompt", queue: true, insert: true };
const paneURL = (id, rest) => "/api/panes/" + id + "/" + rest, stop = (queues) => peerCommand({ target: { pane_id: "p", binding: "b" }, queues }, "interrupt");
assert.deepEqual([stop(true), stop(false)], [["/api/panes/p/queue?binding=b", { op: "stop" }], ["/api/panes/p/keys", { keys: ["ctrl+c"] }]], "its stop holds the queue too");
assert.deepEqual([has({ actions: own }), has({ actions: { ...own, insert: false } }), has({}), has({ actions: own, stale: true })], [[true, true], [true, false], [false, false], [false, false]]);
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
