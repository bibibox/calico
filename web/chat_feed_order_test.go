package web

import (
	"os"
	"path/filepath"
	"testing"
)

// A chat feed takes a Hub's versioned patches in order only: a stale or repeated one is dropped, one
// not on top of what it holds reads the chat again, a connection's first whole view starts anew.
// Letting a linked Hub go ends exactly the feeds through it.
func TestChatFeedOrder(t *testing.T) {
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
  const idx = src.indexOf("function " + name + "(");
  assert.ok(idx >= 0, "missing " + name);
  let b = 0;
  for (let i = src.indexOf("{", src.indexOf(")", idx)); i < src.length; i++) {
    if (src[i] === "{") b++;
    else if (src[i] === "}" && --b === 0) return src.slice(idx, i + 1);
  }
  throw new Error("unterminated " + name);
}
function extractConst(name) {
  const idx = src.indexOf("const " + name + " = ");
  assert.ok(idx >= 0, "missing " + name);
  return src.slice(idx, src.indexOf("\n", idx));
}
const feedStart = src.indexOf("const chatFeeds = new Map();");
assert.ok(feedStart >= 0, "missing chat feed");
const revive = extractFn("reviveChatFeeds");
const feedSrc = src.slice(feedStart, src.indexOf(revive) + revive.length);
// applyPatch with the thread view it keeps in step (threadMsgs, heldView), as the bundle has them.
const patchStart = src.indexOf("function applyPatch("), patchEnd = src.indexOf("const earlierCursor = ", patchStart);
assert.ok(patchStart >= 0 && patchEnd > patchStart, "missing applyPatch");

const ess = [];
class FakeES {
  constructor(url) { this.url = url; this.readyState = 0; this.ls = {}; ess.push(this); }
  addEventListener(t, fn) { (this.ls[t] ||= []).push(fn); }
  close() { this.readyState = 2; }
  emit(t, d) { for (const fn of this.ls[t] || []) fn({ data: d === undefined ? "" : JSON.stringify(d) }); }
}
FakeES.CLOSED = 2;
const rafs = new Map(), timers = new Map();
let rid = 0, tid = 0;
const ctx = {
  EventSource: FakeES, document: { hidden: false },
  requestAnimationFrame: (fn) => { rafs.set(++rid, fn); return rid; },
  cancelAnimationFrame: (id) => rafs.delete(id),
  setTimeout: (fn) => { timers.set(++tid, fn); return tid; },
  clearTimeout: (id) => timers.delete(id),
};
vm.createContext(ctx);
vm.runInContext([
  "let hubs = [];",
  "const remote = new Map(), sidAliases = new Map();",
  "const dropHubLoad = () => {}, dropHubThreads = () => {}, dropTranscriptKeyCaches = () => {}, extendDeltaTextHash = () => {};",
  "const api = async () => ({}), isLoginVisible = () => false, esClosedState = () => EventSource.CLOSED;",
  ...["_rawSigPrefix", "hubMarks", "hubOf", "untag", "paneURL"].map(extractConst),
  ...["routeReq", "openES", "releaseHub"].map(extractFn),
  src.slice(patchStart, patchEnd),
  feedSrc,
  "globalThis.T = { joinChatFeed, releaseHub, paneURL, remote, setHubs: (h) => { hubs = h; } };",
].join("\n"), ctx);
const T = ctx.T;
const flush = () => { const fns = [...rafs.values()]; rafs.clear(); for (const fn of fns) fn(); };
const view = () => { const v = { draws: 0, draw() { v.draws++; } }; return v; };
const texts = (el) => (el._msgs || []).map((m) => m.text).join("|");
const full = (sync, seq, ...ts) => ({ base: 0, from: 0, msgs: ts.map((text, i) => ({ id: "m" + i, text })), sync, seq });
const grow = (sync, seq, text) => ({ base: 0, from: 1, pos: 1, append_text: text, sync, seq });

// ── Versions on one feed ──
{
  const el = {}, v = view();
  T.joinChatFeed(el, T.paneURL("p1", "chat"), v, "run");
  let es = ess.at(-1);
  assert.equal(es.url, "/api/panes/p1/chat");
  es.onopen();
  es.emit("patch", full(1, 1, "q", "a"));
  es.emit("patch", grow(1, 2, "b"));
  flush();
  assert.equal(texts(el), "q|ab");
  assert.equal(v.draws, 1, "one draw a frame");

  // The first patch replayed, or the second again: dropped, the view stays at the second, no new connection.
  es.emit("patch", full(1, 1, "q", "a"));
  es.emit("patch", grow(1, 2, "b"));
  flush();
  assert.equal(texts(el), "q|ab");
  assert.equal(ess.length, 1);

  // EventSource reconnects by itself to a restarted Hub, counting from 1 again: its first whole view is taken.
  es.onopen();
  es.emit("patch", full(1, 1, "q", "z"));
  es.emit("patch", grow(1, 2, "!"));
  assert.equal(texts(el), "q|z!");

  // Not on top of what the feed holds: no version after a versioned one, a skipped count, another sync.
  // Each reads the chat again on a new connection; the old one, closed, lands nowhere.
  for (const [p, why] of [[grow(0, 0, "x"), "unversioned"], [grow(1, 4, "x"), "skipped"], [grow(7, 2, "x"), "other sync"]]) {
    const n = ess.length;
    es.emit("patch", p);
    assert.equal(ess.length, n + 1, why + " reads again");
    assert.equal(es.readyState, 2, why);
    es.emit("patch", grow(1, 3, "late"));
    assert.equal(texts(el), "q|z!", why);
    es = ess.at(-1);
    es.emit("patch", full(1, 1, "q", "z")); // the new connection's whole view, under any sync
    es.emit("patch", grow(1, 2, "!"));
    assert.equal(texts(el), "q|z!", why);
    assert.equal(ess.length, n + 1, why);
  }

  // A view joining late starts from what the feed holds.
  const late = {};
  T.joinChatFeed(late, T.paneURL("p1", "chat"), view(), "run");
  assert.equal(texts(late), "q|z!");
  assert.equal(late._base, 0);

  // An older computer's whole list: no base for a patch left behind. Joining late gets the list; an increment
  // reads again; the next whole view is patches again.
  es.emit("messages", [{ text: "L1" }, { text: "L2" }]);
  assert.equal(texts(el), "L1|L2");
  const lateL = {};
  T.joinChatFeed(lateL, T.paneURL("p1", "chat"), view(), "run");
  assert.equal(texts(lateL), "L1|L2");
  assert.equal(lateL._base, undefined);
  let n = ess.length;
  es.emit("patch", grow(0, 0, "x"));
  assert.equal(ess.length, n + 1, "an increment on a whole list reads again");
  es = ess.at(-1);
  es.emit("patch", full(3, 1, "p", "q"));
  const lateP = {};
  T.joinChatFeed(lateP, T.paneURL("p1", "chat"), view(), "run");
  assert.equal(texts(lateP), "p|q");
  assert.equal(lateP._base, 0);

  // Another transcript: nothing held; its first whole view is taken.
  es.emit("reset");
  const lateR = {};
  T.joinChatFeed(lateR, T.paneURL("p1", "chat"), view(), "run");
  assert.equal(lateR._msgs, undefined);
  es.emit("patch", full(3, 1, "r"));
  assert.equal(texts(el), "r");
  assert.equal(texts(lateR), "r");

  // An older Hub sends no versions: taken as they come.
  const old = {};
  T.joinChatFeed(old, T.paneURL("p2", "chat"), view(), "");
  const oes = ess.at(-1);
  oes.emit("patch", full(0, 0, "q", "a"));
  oes.emit("patch", grow(0, 0, "b"));
  oes.emit("patch", grow(0, 0, "c"));
  assert.equal(texts(old), "q|abc");
  assert.equal(ess.at(-1), oes, "no new connection");
  flush();
}

// ── A linked Hub let go ──
{
  const early = { key: "fixture", name: "F", url: "https://early.example", token: "t1" };
  const other = { key: "other", name: "O", url: "https://other.example", token: "t2" };
  T.setHubs([early, other]);
  const link = (h) => ({ hub: h, es: { close() {} }, lists: {} });
  T.remote.set("fixture", link(early));
  T.remote.set("other", link(other));
  const url = T.paneURL("test!fixture", "chat");
  const a = {}, va = view(), r = {}, vr = view(), b = {}, vb = view(), c = {}, vc = view();
  T.joinChatFeed(a, url, va, "run");
  const esA = ess.at(-1);
  assert.equal(esA.url, "https://early.example/api/panes/test/chat?access_token=t1");
  T.joinChatFeed(r, url, vr, "run2");
  const esR = ess.at(-1);
  T.joinChatFeed(b, T.paneURL("w!other", "chat"), vb, "run");
  const esB = ess.at(-1);
  T.joinChatFeed(c, T.paneURL("local", "chat"), vc, "run");
  const esC = ess.at(-1);
  esA.emit("patch", full(1, 1, "old", "early")); // a draw waiting for the frame
  esB.emit("patch", full(2, 1, "o"));
  esC.emit("patch", full(3, 1, "l"));
  esR.readyState = 2;
  await esR.onerror(); // a retry waiting
  assert.equal(timers.size, 1);

  // Linked again under its key elsewhere.
  const current = { ...early, url: "https://current.example" };
  T.setHubs([current, other]);
  T.releaseHub("fixture", T.remote.get("fixture"));
  assert.equal(T.remote.has("fixture"), false);
  assert.equal(esA.readyState, 2);
  assert.equal(esR.readyState, 2);
  assert.notEqual(esB.readyState, 2, "another Hub's feed stays");
  assert.notEqual(esC.readyState, 2, "this Hub's feed stays");
  assert.equal(timers.size, 0, "its retry is dropped");
  flush();
  assert.equal(va.draws, 0, "its waiting draw is dropped");
  assert.equal(vb.draws, 1);
  assert.equal(vc.draws, 1);

  // The same chat joined again: a new connection to the current address, nothing of the old one.
  const a2 = {}, va2 = view();
  T.joinChatFeed(a2, url, va2, "run");
  const esA2 = ess.at(-1);
  assert.equal(esA2.url, "https://current.example/api/panes/test/chat?access_token=t1");
  assert.equal(a2._msgs, undefined);
  esA.emit("patch", full(1, 1, "late"));
  flush();
  assert.equal(a2._msgs, undefined, "the old stream writes nowhere");
  assert.equal(va2.draws, 0);

  // The old view joining again shares the new feed, which stays open.
  const n = ess.length;
  T.joinChatFeed(a, url, va, "run");
  assert.equal(ess.length, n);
  assert.notEqual(esA2.readyState, 2);
  esA2.emit("patch", full(4, 1, "new"));
  assert.equal(texts(a), "new");
  assert.equal(texts(a2), "new");
}
console.log("ok");
`
	if out, err := runNodeScript(t, "", "(async () => {"+script+"})().catch((e) => { console.error(e); process.exit(1); });", tmpJS); err != nil {
		t.Fatalf("chat feed order test failed: %v\n%s", err, out)
	}
}
