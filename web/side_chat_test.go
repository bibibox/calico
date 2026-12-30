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
		cutJS(t, "12e-side-chat.js", "  const sideChat = {", "  $(\"#d-side\")?.addEventListener")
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
	if !strings.Contains(cutJS(t, "02-sidebar-routing.js", "  function route(", "\n  }\n"), "syncSidePanel()") {
		t.Error("route() leaves the panel up on another page")
	}
}
