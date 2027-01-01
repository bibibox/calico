package web

import "testing"

// A pane's chat I come to (opened, or back in front) with a finish not read
// yet starts at that turn's closing reply: over the place it was left at, once
// its live view holds the reply. A finish I watched, one I left mid-chat, a
// turn ending in a question or an error, and a finish read elsewhere leave the
// chat as it opens otherwise.
func TestSessionOpensAtUnreadReply(t *testing.T) {
	t.Parallel()
	code := projJSCut(t, "01-auth-state-notify.js", "  let paneCameAt = 0", "  function markPaneSeen(") +
		projJSCut(t, "12d-session-card.js", "  function chatPlaceKey(", "  function saveChatPlace(")
	if out, err := runNodeScript(t, "", `
const assert = require("node:assert/strict"), vm = require("node:vm");
const PANE = "w1:p1", NOW = 1797868980000;
let now = NOW, nodes = {}, pins = [];
const sc = { scrollTop: 0, scrollHeight: 0, clientHeight: 600, getBoundingClientRect: () => ({ top: 50 }) };
const th = { _streamFollowBottom: false };
const pane = { pane_id: PANE, status: "done", updated: "" };
const c = vm.createContext({ Date: Object.assign(function () {}, { now: () => now, parse: Date.parse }), state: { agents: [pane] }, effectiveAgentStatus: (v) => v.status,
  chatPlaces: new Map(), paneSid: () => "", canonSid: (k) => k, extDraftScope: (k) => "x:" + k, $: () => th, scroller: () => sc,
  curMode: () => "chat", esOpenState: () => 1, flushThreadStreamPacer() {}, nearBottom: () => sc.scrollHeight - sc.scrollTop - sc.clientHeight < 80, flushChatDraw() {}, cancelThreadScrollPin() {}, stopStreamBottomFollow() {}, markProgrammaticScroll() {}, isCoarsePrimary: () => false,
  armThreadAnchorPin: (el, o) => pins.push(o.anchors[0]),
  getThreadTurnNodes: () => [{ querySelector: (s) => nodes[/"(.+)"/.exec(s)[1]] || null }] });
vm.runInContext(process.argv[1] + "\nglobalThis.came = (at) => { paneCameAt = at; }; globalThis.lands = (id) => { if (id !== undefined) paneLands = id; return paneLands; };", c);

// Segments of the last turn, prose at the tops given (from the scroller's content top).
const show = (kinds, tops, height) => {
  let n = 0;
  nodes = {};
  th._grp = { turns: [{ segments: kinds.map((kind) => ({ kind })) }] };
  for (const top of tops) nodes["rep:" + n++] = { getBoundingClientRect: () => ({ top: 50 + top - sc.scrollTop }) };
  sc.scrollHeight = height;
  sc.scrollTop = height - 600; // it opens at its end
  pins = [];
};
Object.defineProperty(sc, "scrollTop", { get() { return this._st || 0; }, set(v) { this._st = Math.max(0, Math.min(v, this.scrollHeight - this.clientHeight)); } });
const feed = (status, seq = 1) => { th._chatView = { pane: PANE, feed: { seq, es: { readyState: 1 }, live: status && { status } } }; };
const at = (ms) => { pane.updated = new Date(ms).toISOString(); };

// What counts as news I came to.
c.came(NOW); at(NOW - 1000);
assert.equal(c.cameToFinish(PANE), true, "finished before I came");
assert.equal(c.cameToFinish(PANE), false, "once per coming");
c.came(NOW); at(NOW + 1000);
assert.equal(c.cameToFinish(PANE), false, "finished while I watch");
at(NOW - 1000); pane.status = "idle";
assert.equal(c.cameToFinish(PANE), false, "read already");
pane.status = "done"; pane.stale = true;
assert.equal(c.cameToFinish(PANE), false, "a stale sample tells nothing");
pane.stale = false;
now = NOW + 16000;
assert.equal(c.cameToFinish(PANE), false, "heard of long after I came");
pane.updated = "";
now = NOW + 60000;
assert.equal(c.cameToFinish(PANE), false, "no finish time: not one that shows up later");
now = NOW + 500;
assert.equal(c.cameToFinish(PANE), true, "no finish time: one there as I came");

// Opened over a saved place: waits for the live view, then the reply's first piece is at the top.
c.chatPlaces.set("p:" + PANE, { scrollTop: 30, atBottom: false });
c.lands(PANE);
c.openChatPlace(th, "p:" + PANE);
assert.ok(th._restore.land && c.lands() === "", "over the place it was left at, this once");
show(["interim", "steps", "reply", "reply", "steps"], [100, 900, 1500], 3000);
feed("done", 0); c.landOnReply(th);
assert.ok(th._restore && sc.scrollTop === 2400, "no patch on this connection yet: at its end");
feed("working"); c.landOnReply(th);
assert.ok(th._restore && sc.scrollTop === 2400, "the reply may not be in yet");
feed("idle"); th._chatView.feed.es.readyState = 0; c.landOnReply(th);
assert.ok(th._restore && sc.scrollTop === 2400, "reconnecting: what it holds is from before");
feed("done"); c.landOnReply(th);
assert.deepEqual([sc.scrollTop, th._restore, pins.length, th._landedAt], [888, null, 1, 888]);
c.openChatPlace(th, "p:" + PANE);
assert.equal(th._restore.scrollTop, 30, "read: the place it was left at");

// Fits on the screen: at the end, following it.
const land = () => { th._restore = null; c.landChat(PANE); return sc.scrollTop; };
show(["steps", "reply"], [2500], 3000);
assert.deepEqual([land(), th._landedAt], [2400, -1]);
// Ends in something else to see: at the end.
for (const last of ["ask", "api-error", "interim"]) {
  show(["reply", last], [900, 1500], 3000);
  assert.equal(land(), 2400, last);
}
// Back in front while reading further up: stays there.
show(["reply"], [900], 3000);
sc.scrollTop = 300;
assert.deepEqual([land(), th._restore], [300, null]);
// Its chat not open yet: it opens so.
th._chatView = { pane: "w9:p9" };
c.landChat(PANE);
assert.equal(c.lands(), PANE);
// Never late: a wait over 15s is off.
feed("working"); show(["reply"], [900], 3000); land();
now += 16000; feed("done"); c.landOnReply(th);
assert.deepEqual([sc.scrollTop, th._restore], [2400, null]);
`, code); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
