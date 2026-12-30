package web

import "testing"

// What the send button plays, the real module and composer in node with a clock of the test's own.
func TestSendButtonPlays(t *testing.T) {
	t.Parallel()
	module, err := rawFS.ReadFile("js/05e-send-button.js")
	if err != nil {
		t.Fatal(err)
	}
	script := `
let timers = [], modSend = false;
const setTimeout = (fn, ms) => { const t = { fn, ms }; timers.push(t); return t; }, clearTimeout = (t) => { timers = timers.filter((x) => x !== t); };
const tick = (ms) => { assert(timers.length === 1 && timers[0].ms === ms, "one timer of " + ms + ", not " + timers.map((t) => t.ms)); timers.shift().fn(); };
const performance = { now: () => 0 }, document = { hidden: false }, Event = class {}, prefersReducedMotion = () => false;
const assert = (ok, what) => { if (!ok) throw new Error(what); };
const tx = (k, s) => s, toast = () => {}, store = { get: () => modSend ? "mod" : "enter" }, prefs = { sendKey() { throw new Error("composers bind before prefs is set"); } };
const canonSid = (k) => k, $ = () => null, grow = () => {}, seedUploadedThumbs = () => {}, renderReplyNotes = () => {};
const headAt = "0px 8px", getComputedStyle = () => ({ translate: headAt });
const classes = () => { const s = new Set(); return { add: (c) => s.add(c), remove: (c) => s.delete(c), contains: (c) => s.has(c), toggle: (c, on) => on ? s.add(c) : s.delete(c) }; };
const el = () => ({ on: {}, dataset: {}, classList: classes(), props: {}, style: { setProperty(k, v) { this[k] = v; } }, addEventListener(t, f) { this.on[t] = f; }, querySelector: () => ({}) });
` + string(module) +
		cutJS(t, "11b-prefs-ui.js", "  function sendTitle(", "  function syncThemeColor(") +
		cutJS(t, "20-input-menus-boot.js", "  function trackIME(", "  // Newline edit") +
		cutJS(t, "20-input-menus-boot.js", "  function bindComposer(", "  // Composers edit in CodeMirror") + `
const composer = (opts, send = async () => {}) => {
  const form = el(), btn = el(), input = { value: "", addEventListener(t, f) { (this.on ||= {})[t] = f; }, setSelectionRange() {} };
  let scope = "";
  const c = bindComposer(form, input, send, null, { sendBtn: btn, scope: () => scope, ...opts }), go = (s) => { scope = s; c.syncScope(); };
  const type = (s) => { input.value = s; input.on.input(); };
  return { form, btn, input, type, go, rekey: c.rekey, submit: () => form.on.submit({ preventDefault() {} }), feed: () => form.dataset.feed || "" };
};
(async () => {
  // A composer that only sends: caught, then done.
  const a = composer();
  await a.submit();
  assert(!a.feed() && !timers.length, "nothing to send, nothing to play");
  a.type("hi");
  const sent = a.submit();
  assert(a.feed() === "send" && !a.form.classList.contains("has-text"), "the fish leaps as the draft leaves, before the answer");
  await sent;
  tick(1000);
  assert(a.feed() === "done" && a.form.style["--feed-from"] === "-28px", "it leaves from where the head is");
  tick(1450);
  assert(!a.feed() && !timers.length, "over");

  // The next message cuts the ending short, and so does the draft of a send that failed.
  a.type("hi"); await a.submit(); tick(1000);
  a.type("n");
  assert(!a.feed() && !timers.length, "a new draft shows its own fish at once");
  const b = composer({}, async () => { throw new Error("no"); });
  b.type("hi"); await b.submit();
  assert(b.input.value === "hi" && !b.feed() && !timers.length, "a message that came back is a fish again");

  // The open session: it waits for the run, and the bones are for one that ended by itself.
  const stop = el(); stop.hidden = true;
  const run = (c, on, id = "p", ended = true) => { stop.hidden = !on; feedRun(c.form, stop, id, ended); };
  const p = composer({ feedAfter: () => stop.hidden ? "wait" : "" });
  const sendOne = async () => { p.type("hi"); await p.submit(); tick(1000); };
  await sendOne();
  assert(p.feed() === "wait", "sent, not yet running");
  run(p, true);
  assert(!p.feed() && !timers.length, "from here on the stop shows the run");
  run(p, true); run(p, false);
  assert(p.feed() === "done", "ended by itself");
  tick(1450); run(p, false);
  assert(!p.feed(), "said once");
  run(p, true); p.form._feedCut = true; run(p, false);
  assert(p.feed() === "stop", "interrupted: no bones");
  tick(620);
  run(p, true); run(p, false, "p", false);
  assert(p.feed() === "stop", "waiting for me or failed: no bones");
  tick(620);
  run(p, true, "p"); run(p, false, "q");
  assert(!p.feed() && !timers.length, "another session opened: its cat did nothing");
  run(p, true); p.type("hi"); const late = p.submit(); run(p, false);
  assert(p.feed() === "send", "the last run ending does not cut a fish in the air");
  await late; tick(1000);
  assert(p.feed() === "wait", "it waits for the next run");
  run(p, true); run(p, false, "");
  assert(!p.feed() && !timers.length, "a terminal shows no cat to send off");
  run(p, true); p.go("other"); p.go(""); run(p, false);
  assert(!p.feed() && !timers.length, "a run that ended while I was away ends unseen");
  run(p, true); await sendOne();
  assert(!p.feed(), "a follow-up to a running agent goes back to the run");
  run(p, true); p.type("draft"); run(p, false);
  assert(!p.feed(), "a draft in the box is never covered");
  p.type(""); await sendOne(); tick(8000);
  assert(p.feed() === "stop", "a run that never showed: it gives up quietly");
  tick(620);
  p.go("p:new:1"); p.type("hi"); const first = p.submit(); p.rekey("p:new:1", "sid");
  assert(p.feed() === "send" && timers.length === 1, "a new chat got its session: the fish flies on");
  await first; p.go("other");
  assert(!p.feed() && !timers.length, "it stays with its conversation");

  assert(sendTitle() === "发送 (Enter)", "title"); modSend = true;
  assert(sendTitle() === "发送 (⌘/Ctrl + Enter)", "title follows the send key");
})().catch((e) => { console.error(e); process.exit(1); });
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// A new chat's first message: its composer and bubble set out from the box it was typed in.
func TestFirstMessageGlides(t *testing.T) {
	t.Parallel()
	script := `
const assert = require("node:assert/strict");
let live = true, frame, swapped, fed = [], bubble;
const gmLive = () => live, playFeed = (_, what) => fed.push(what), gmIn = (e, c) => e.classList.add(c), getComputedStyle = () => ({ backgroundColor: "white" });
const ResizeObserver = class { constructor(f) { frame = () => f([], { disconnect() {} }); } observe() {} };
const MutationObserver = class { constructor(f) { swapped = f; } observe() {} disconnect() { swapped = null; } };
const el = (left, top, width, height) => ({ classList: new Set(), moves: [], getBoundingClientRect: () => ({ left, top, width, height, bottom: top + height }),
  animate(k, o) { const a = { start: k[0], ms: o.duration, startTime: null, cancel() { this.gone = true; } }; this.moves.push(a); return a; } });
Set.prototype.contains = Set.prototype.has;
Set.prototype.toggle = function (c, on) { return on ? this.add(c) : this.delete(c); };
const fade = { animationName: "nc-in", startTime: 99 }, spin = { animationName: "spin", startTime: 99 };
const box = el(356, 767, 819, 90), bar = el(), form = el(), page = { "#composer": form, "#detail": el(), "#v-new": el(), "#thread": el() };
page["#thread"].getAnimations = () => [fade, spin];
form.querySelector = () => box; box.querySelector = () => bar;
const $ = (s) => s === "#thread .turn > .msg.user:not(.is-media-only)" ? bubble : page[s];
` + cutJS(t, "07g-project-launch.js", "  function ncGlide(", "  function ncFailed(") + `
bubble = el(912, 90, 250, 40);
const from = { left: 508, top: 392, width: 795, height: 122, bottom: 514 };
ncGlide(from);
assert.deepEqual([fed, form.moves.length], [["send"], 0], "the fish flies at once, the rest once it is laid out");
frame();
// The composer is 24px wider and 32px lower than the box: it starts at that one's size, its right and bottom edges on it.
assert.deepEqual([form.moves[0].start.translate, box.moves[0].start.margin, bar.moves[0].start.marginTop], ["140px -343px", "-32px 12px 0", "32px"]);
assert.deepEqual(bubble.moves[0].start, { translate: "-404px 302px", backgroundColor: "white" }, "the text where I typed it");
form.moves[0].startTime = 7;
swapped();
assert.equal(bubble.moves.length, 1, "the same bubble moves once");
bubble = el(912, 90, 250, 40);
swapped();
assert.deepEqual([bubble.moves[0].start.translate, bubble.moves[0].startTime], ["-404px 302px", 7], "the transcript's own line flies on in its place");
assert.deepEqual([fade.startTime, spin.startTime], [7, 99], "what fades in with it goes on too");
form.moves[0].onfinish();
assert.equal(swapped, null);
form.moves = []; bubble = el(912, 90, 250, 40);
ncGlide(from, true); frame(); swapped();
assert.deepEqual([form.moves.length, bubble.moves.length, page["#thread"].classList.has("with-files")], [1, 0, true], "a message whose files are still going up fades in, its box glides");
ncGlide(from, false);
assert.equal(page["#thread"].classList.has("with-files"), false, "the next chat's text flies again");
form.moves = []; bubble = null;
ncGlide(from); frame();
bubble = el(912, 410, 250, 40); swapped();
assert.deepEqual([form.moves.length, bubble.moves.length], [1, 0], "a message with images or files does not fly");
page["#detail"].classList.delete("is-arriving");
swapped();
assert.deepEqual([form.moves[0].gone, swapped], [true, null], "another session opened on the way stands still");
form.moves = [];
ncGlide(from); page["#detail"].classList.delete("is-arriving"); frame();
assert.equal(form.moves.length, 0, "left before it was drawn");
frame = null; live = false;
ncGlide(from);
assert.equal(frame, null, "nothing moves with reduced motion");
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
