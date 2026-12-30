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
const canonSid = (k) => k, grow = () => {}, seedUploadedThumbs = () => {}, renderReplyNotes = () => {};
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
  return { form, btn, input, type, go, submit: () => form.on.submit({ preventDefault() {} }), feed: () => form.dataset.feed || "" };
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

  assert(sendTitle() === "发送 (Enter)", "title"); modSend = true;
  assert(sendTitle() === "发送 (⌘/Ctrl + Enter)", "title follows the send key");
})().catch((e) => { console.error(e); process.exit(1); });
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
