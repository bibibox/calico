package web

import (
	"strings"
	"testing"
)

// A side chat's rows leave every list of the page for the panel beside their source; there each chat has its own frame,
// which stays while its session moves between pane and history and goes with the panel, and hands text back to its source
// alone. A side chat's own page (SIDE_PAGE) keeps the rows.
func TestSideChatPanel(t *testing.T) {
	t.Parallel()
	code := cutJS(t, "00a-session-store.js", "  // Side chats' rows:", "  const newSessionScope") +
		cutJS(t, "00a-session-store.js", "  function composeSessionRows(field) {", "  // Signed out, or another account") +
		cutJS(t, "01-auth-state-notify.js", "  function mergedState() {", "  // This Hub's state, full:") +
		cutJS(t, "12e-side-chat.js", "  const sideChat = {", "  $(\"#d-side\")?.addEventListener") +
		"\n  var sideBox = { " + cutJS(t, "20-input-menus-boot.js", "beforeSend: () => { const v = find(current); return sideChat.src", " });\n") + " };\n"
	out, err := runNodeScript(t, "", `
const assert = require("node:assert/strict"), vm = require("node:vm");
const code = "var localState, state, hubs = [], remote = new Map(), localSessions = { hist: { fact: null }, ext: { fact: null } };\n" + process.argv[1];
function page(sidePage) {
  const els = {}, listeners = {};
  const el = (id) => (els[id] ||= { hidden: false, value: "", dataset: {}, title: "", textContent: "", kids: [], focus() {}, classList: { on: {}, toggle(c, v) { this.on[c] = v; }, contains() {} },
    append(k) { this.kids.push(k); k.remove = () => { this.kids = this.kids.filter((x) => x !== k); }; } });
  const c = { SIDE_PAGE: sidePage, view: "pane", current: "w1:p1", console, location: { origin: "http://hub", hash: "" }, parent: { postMessage: (m, o) => c.posted.push([m.calicoSide, o]) }, posted: [], quoted: [],
    $: (s, box) => (s === "iframe" || s === "#side-chat iframe" ? el("#sdc-body").kids[0] : el(s)),
    document: { createElement: () => ({ dataset: {}, contentWindow: {} }), addEventListener() {} },
    addEventListener: (t, f) => { listeners[t] = f; }, find: (id) => c.state.agents.find((a) => a.pane_id === id), actsOf: (v) => v?.actions || {}, tx: (k, zh) => zh, esc: String, sepTime: String, syncPick() {},
    echoBubbleHTML: (text) => text, syncExpandedPrompts: (box) => { box.folds = true; }, paneCmd: (v) => ({ target: v.pane_id }), loadHistory: async () => {}, toast() {}, api: () => new Promise((ok, fail) => { c.answer = { ok, fail }; }),
    transcriptKey: (s) => s.kind + "/" + s.session, effectiveAgentStatus: (a) => a.status, quoteIntoDraft: (_, t) => c.quoted.push(t), paneInput: {}, peerActions: () => null, hubList: () => null };
  c.window = c;
  vm.createContext(c);
  vm.runInContext(code, c);
  c.land = (agents, hist) => { c.localState = { ok: true, agents, todo: agents.map((a) => ({ kind: "ask", pane_id: a.pane_id })) }; c.localSessions.hist.fact = { sessions: hist }; c.hist = c.composeSessionRows("hist"); c.state = c.mergedState(); };
  return Object.assign(c, { el, listeners });
}
const main = { pane_id: "w1:p1", kind: "claude", session: "S", sid: "s0", actions: { fork: true } };
const side = (pane, sid, at, status, of = "S") => ({ pane_id: pane, kind: "claude", session: sid, sid, status, forked_from: { kind: "claude", session: of, side: "Q " + sid, at } });
const rows = [main, side("w2:p1", "a", "2026-01-01T00:00:00Z", "idle"), side("w3:p1", "b", "2026-01-02T00:00:00Z", "blocked"), side("w4:p1", "z", "2026-01-03T00:00:00Z", "idle", "OTHER")];

let c = page(true);
c.land(rows, []);
assert.equal(c.state.agents.length, 4, "a side chat's own page keeps its row");

c = page(false);
c.land(rows, [{ id: "h1", kind: "claude", session: "x" }, { id: "h2", kind: "claude", session: "c", sid: "c", forked_from: { kind: "claude", session: "S", side: "Q c", at: "2025-12-31T00:00:00Z" } }]);
assert.deepEqual([c.state.agents.map((a) => a.pane_id), c.state.todo.map((t) => t.pane_id), c.hist.map((h) => h.id)].join(";"), "w1:p1;w1:p1;h1", "no list shows a side chat");

// With another Hub's dialogs merged in, the order stays the Hub's: what the assistant may answer goes after the cards.
{
  const m = page(false), dialog = (id, day, kind) => ({ id, kind: "ask", pane_id: id, at: "2026-01-0" + day + "T00:00:00Z", blocked_kind: kind });
  m.localState = { ok: true, agents: [], todo: [dialog("mine", 1), { id: "e1", kind: "opt" }, dialog("helped", 4, "router")] };
  m.remote.set("h2", { state: { agents: [], shells: [], machines: [], todo: [dialog("theirs", 2), dialog("their-helped", 3, "router")] } });
  assert.equal(m.mergedState().todo.map((t) => t.id).join(" "), "theirs mine e1 helped their-helped");
}
assert.equal(vm.runInContext("sideChatsOf('claude/S')", c).map((x) => x.sid + x.hash).join(" "), "b#/p/w3%3Ap1 a#/p/w2%3Ap1 c#/h/h2", "its source's, newest first, ended ones too");

const run = (s) => vm.runInContext(s, c), frame = () => c.el("#sdc-body").kids[0];
run("syncSidePanel()");
assert.deepEqual([c.el("#side-chat").hidden, c.el("#d-side").hidden, c.el("#d-side").classList.on.attn], [true, false, true], "closed, its button tells one waits");
run("sideChat.open.set('claude/S', 'a'); syncSidePanel()");
const f = frame();
assert.deepEqual([c.el("#side-chat").hidden, f.src, c.el("#sdc-form").hidden], [false, "/?side=1#/p/w2%3Ap1", true], "the chat picked, in its frame");
c.land([main], [{ id: "h9", kind: "claude", session: "a", sid: "a", forked_from: rows[1].forked_from }]);
run("syncSidePanel()");
assert.equal(frame(), f, "its session went to history: the frame follows it by itself");
const say = (d, source, origin = "http://hub") => c.listeners.message({ data: d, source, origin });
say({ calicoSide: "no" }, {});
say({ calicoSide: "no" }, f.contentWindow, "http://evil");
say({ calicoSide: "yes" }, f.contentWindow);
assert.deepEqual([...c.quoted], ["yes"], "only its frame hands text back");
run("sideChat.open.set('claude/S', ''); syncSidePanel()");
assert.deepEqual([frame(), c.el("#sdc-form").hidden], [undefined, false], "a new one starts at its question");
run("sideChat.open.set('claude/S', 'a'); syncSidePanel(); closeSideChat()");
assert.deepEqual([c.el("#side-chat").hidden, frame()], [true, undefined], "put away, nothing keeps watching it");
run("sideChat.open.set('claude/S', 'a'); syncSidePanel()");
const note = { quote: "quoted", body: "change this" };
frame().contentWindow.calicoSideNotes = () => [note];
assert.equal(run("hasSideChatDraft()"), true, "a comment alone blocks an update");
run("closeSideChat()");
// The stored objects must have the parent's prototypes, including the array and its items.
assert.deepEqual(run("sideChat.drafts.get('a')"), run("({ text: '', notes: [{ quote: 'quoted', body: 'change this' }] })"));
assert.notEqual(run("sideChat.drafts.get('a').notes[0]"), note, "the old frame is released");
run("sideChat.drafts.clear(); sideChat.open.set('claude/S', 'a'); syncSidePanel()");
frame().contentWindow.calicoSideDraft = () => "half a thought";
c.state.agents[0].actions = { read: true };
c.state.agents[0].stale = true;
run("syncSidePanel()");
assert.equal(c.el("#side-chat").hidden, false, "a row stale for a moment closes nothing");
c.view = "calico";
run("syncSidePanel()");
assert.deepEqual([c.el("#side-chat").hidden, frame(), run("sideChat.drafts.get('a')")], [true, undefined, "half a thought"], "gone with its page, what was typed kept");

// My question shows from the moment it is sent: here while the chat opens and its frame loads, then in the frame.
(async () => {
  Object.assign(main, { stale: false, actions: { fork: true } });
  c = page(false);
  c.land([main], []);
  const asked = () => (c.el("#sdc-asked").hidden ? "" : c.el("#sdc-asked").innerHTML.split("<")[0]), note = () => !c.el("#sdc-note").hidden;
  const ask = (text) => run("startSideChat(" + JSON.stringify(text) + ", { key: 'claude/S', target: {}, src: { kind: 'claude', session: 'S' } })");
  const leave = () => { c.view = "calico"; run("syncSidePanel()"); assert.equal(frame(), undefined); c.view = "pane"; run("syncSidePanel()"); };
  run("sideChat.open.set('claude/S', ''); syncSidePanel()");
  assert.deepEqual([asked(), note(), c.el("#sdc-form").hidden], ["", true, false], "a new one says what it is for");
  let sent = ask("why?");
  assert.deepEqual([asked(), note(), c.el("#sdc-form").hidden, c.el("#sdc-asked").folds], ["why?", false, true, true]);
  leave();
  assert.equal(asked(), "why?", "still opening when I am back");
  c.answer.ok({ pane_id: "w9:p1", sid: "n", sent: true });
  await sent;
  c.land([main], []); // a state read before it began
  leave();
  assert.deepEqual([asked(), frame()?.src], ["why?", "/?side=1#/p/w9%3Ap1"], "the state does not list it yet: the reply says where it is");
  frame().contentWindow.calicoSideDraft = () => "";
  frame().onload();
  assert.equal(asked(), "why?", "loaded, its frame has drawn nothing yet");
  c.calicoSideShown("n");
  assert.equal(asked(), "", "the frame shows it");
  let q = { text: "why?", at: 5 };
  frame().contentWindow.calicoSideQuestion = () => q;
  leave();
  assert.deepEqual([asked(), c.calicoSideQuestions.get("n").at], ["why?", 5], "no transcript had it when I left: the next frame gets it");
  c.calicoSideShown("n");
  leave();
  assert.equal(asked(), "", "its transcript had it");
  c.land([main, side("w9:p1", "n", "2026-01-05T00:00:00Z", "idle")], []);
  run("syncSidePanel()");
  c.land([main], []);
  assert.equal(run("sideChatsOf('claude/S')").length, 0, "listed once, it is the state's to list");
  run("sideChat.open.set('claude/S', 'later'); syncSidePanel()");
  assert.deepEqual([frame(), note(), c.el("#sdc-form").hidden], [undefined, true, true], "one no list has yet is being opened, never an empty panel");

  run("sideChat.open.set('claude/S', ''); syncSidePanel()");
  sent = ask("again");
  c.answer.fail(new Error("refused"));
  await assert.rejects(sent);
  assert.deepEqual([asked(), note(), c.el("#sdc-form").hidden], ["", true, false], "refused: its box has it back");
  sent = ask("held");
  c.answer.ok({ pane_id: "w8:p1", sid: "h", sent: false });
  await sent;
  assert.deepEqual([asked(), run("sideChat.drafts.get('h')")], ["", "held"], "not sent: a draft, no message");
  // Put away and opened again while it starts, the state and history listing it already: it is still being opened.
  run("sideChat.open.set('claude/S', '')");
  sent = ask("slow");
  c.land([main, side("w6:p1", "s", "2026-01-06T00:00:00Z", "working")], []);
  run("closeSideChat()");
  await run("openSideChat()");
  assert.deepEqual([asked(), frame()], ["slow", undefined]);
  c.answer.ok({ pane_id: "w6:p1", sid: "s", sent: true });
  await sent;
  assert.deepEqual([asked(), frame().src, run("sideRows.started.has('s')")], ["slow", "/?side=1#/p/w6%3Ap1", false], "its frame loads with the question to show");
  // Picked from history meanwhile, its frame loaded without the question: it loads again where the chat runs, with it.
  run("sideChat.open.set('claude/S', '')");
  sent = ask("picked");
  c.land([main], [{ id: "h5", kind: "claude", session: "p", sid: "p", forked_from: side("", "p", "2026-01-07T00:00:00Z").forked_from }]);
  run("sideChat.open.set('claude/S', 'p'); syncSidePanel()");
  assert.equal(frame().src, "/?side=1#/h/h5");
  c.answer.ok({ pane_id: "w5:p1", sid: "p", sent: true });
  await sent;
  assert.deepEqual([asked(), frame().src], ["picked", "/?side=1#/p/w5%3Ap1"]);
  // Not sent, it is there to send again, ahead of what I typed in that frame.
  run("sideChat.open.set('claude/S', '')");
  sent = ask("held too");
  c.land([main, side("w5:p2", "p2", "2026-01-07T00:00:00Z", "idle")], []);
  run("sideChat.open.set('claude/S', 'p2'); syncSidePanel()");
  const picked = frame();
  picked.contentWindow.calicoSideDraft = () => "typed";
  c.answer.ok({ pane_id: "w5:p2", sid: "p2", sent: false });
  await sent;
  assert.deepEqual([asked(), frame() !== picked, run("sideChat.drafts.get('p2').text")], ["", true, "held too\ntyped"]);
  // Listed, then ended, all while I was elsewhere: history has it, no pane does.
  run("sideChat.open.set('claude/S', '')");
  sent = ask("gone");
  c.land([main], []);
  c.answer.ok({ pane_id: "w4:p1", sid: "e", sent: true });
  await sent;
  c.view = "calico";
  run("syncSidePanel()");
  const row = side("w4:p1", "e", "2026-01-08T00:00:00Z", "idle");
  c.land([main, row], []);
  c.land([main], [{ id: "h4", kind: "claude", session: "e", sid: "e", forked_from: row.forked_from }]);
  c.view = "pane";
  run("syncSidePanel()");
  assert.equal(frame().src, "/?side=1#/h/h4");
  // One session's chat being opened holds no other's.
  run("sideChat.open.set('claude/S', '')");
  sent = ask("mine");
  const answer = c.answer;
  c.land([main, { ...main, pane_id: "w3:p1", session: "T", sid: "s1" }], []);
  c.current = "w3:p1";
  run("sideChat.open.set('claude/T', ''); syncSidePanel()");
  assert.deepEqual([asked(), c.el("#sdc-form").hidden, run("sideBox.beforeSend()").key], ["", false, "claude/T"]);
  c.current = "w1:p1";
  run("syncSidePanel()");
  assert.equal(run("sideBox.beforeSend()"), false, "one at a time beside a session");
  answer.ok({ pane_id: "w2:p9", sid: "m", sent: true });
  await sent;
  c.current = "w1:p1";
  c.land([main], []);
  // A sign-in page in its place tells nothing.
  sent = (run("sideChat.open.set('claude/S', '')"), ask("behind a gateway"));
  c.answer.ok({ pane_id: "w7:p1", sid: "g", sent: true });
  await sent;
  assert.equal(asked(), "behind a gateway");
  frame().onload();
  assert.equal(asked(), "");
})().catch((err) => { console.error(err); process.exit(1); });
`, code)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// What its frame hands over: a message a question there holds back, ahead of what is typed since.
	out, err = runNodeScript(t, "", `
const assert = require("node:assert/strict"), window = {}, paneInput = { value: "" }, view = "pane";
let text = "", kept = "";
const askedKeep = () => kept;
`+cutJS(t, "12e-side-chat.js", "    window.calicoSideDraft = ", "\n")+`
const is = (want) => assert.equal(window.calicoSideDraft(), want);
is("");
paneInput.value = "typed";
is("typed");
kept = "held";
is("held\ntyped");
paneInput.value = "";
is("held");
`)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// The frame: my question stands as a new chat's first message till the transcript has it, and its panel is told once
	// the thread shows; one whose session has ended is history's to show.
	out, err = runNodeScript(t, "", `
const assert = require("node:assert/strict");
function frame(hash, question) {
  const window = {}, location = { hash }, ncTurns = new Map(), told = [], sid = "n", late = [];
  const parent = { calicoSideQuestions: new Map(question ? [["n", question]] : []), calicoSideShown: (s) => told.push(s) };
  const ncFirstMessage = (text, at) => ({ kind: "user", text, started_at: at }), ncAwaitLine = (id) => late.push(id), $ = () => ({});
  let drawn;
  class MutationObserver { constructor(f) { drawn = () => f([], this); } observe() {} disconnect() { drawn = null; } }
`+cutJS(t, "12e-side-chat.js", "    const pane = decodeURIComponent(", "    document.addEventListener(\"click\"")+`
  return { window, ncTurns, told, late, draw: () => drawn?.() };
}
let f = frame("#/p/w9%3Ap1", { text: "why?", at: 5 });
assert.deepEqual([f.ncTurns.get("w9:p1").msg.text, f.told, f.late], ["why?", [], ["w9:p1"]]);
f.draw();
assert.deepEqual([f.told, f.window.calicoSideQuestion()], [["n"], { text: "why?", at: 5 }]);
f.ncTurns.delete("w9:p1");
assert.equal(f.window.calicoSideQuestion(), undefined);
f = frame("#/h/h1", { text: "why?", at: 5 });
assert.deepEqual([f.ncTurns.size, f.told], [0, ["n"]]);
f = frame("#/p/w9%3Ap1");
assert.deepEqual([f.ncTurns.size, f.told], [0, []]);
`)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// In developer mode too it opens in its chat, which alone shows the question; its terminal is still a tap away.
	out, err = runNodeScript(t, "", `
const assert = require("node:assert/strict");
const opens = (SIDE_PAGE) => {
  const store = { get: () => "screen" };
  let mode = "", shellMode, detailPeekMode, detailBinding;
`+cutJS(t, "12-agent-view.js", "  const openingMode = ", "\n")+"\n"+cutJS(t, "12-agent-view.js", "  function resetPaneMode() {", "\n  }\n")+`
  }
  resetPaneMode();
  return mode;
};
assert.deepEqual([opens(true), opens(false)], ["chat", "screen"]);
`)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(cutJS(t, "11a-ext-history.js", "  function showSessionList(", "\n  }\n"), "syncSidePanel()") {
		t.Error("a side chat found in history opens nothing: the panel waits for it")
	}
	// Its frame is as narrow as a phone; on a computer it keeps the session's type size, a phone its 16px boxes.
	css := string(AppCSS())
	for _, rule := range []string{
		"@media (max-width: 760px) and (pointer: coarse) {\n  :is(#super-composer, #composer, #x-composer, #nc-composer, #sdc-form) .cm-input .cm-editor { font-size: 16px; }",
		"@media (pointer: fine) { html[data-side-page] .msg { --msg-size: var(--msg-fs, 15px); } }",
	} {
		if !strings.Contains(css, rule) {
			t.Errorf("css: %q not found", rule)
		}
	}
	if n := strings.Count(css, ".cm-input .cm-editor { font-size: 16px; }"); n != 2 {
		t.Errorf("css: %d rules make a composer 16px, want the phone's and the large text setting's", n)
	}
	if !strings.Contains(cutJS(t, "02-sidebar-routing.js", "  function route(", "\n  }\n"), "syncSidePanel()") {
		t.Error("route() leaves the panel up on another page")
	}
}
