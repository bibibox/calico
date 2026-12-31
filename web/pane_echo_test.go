package web

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// A message just sent waits after the thread, in the thread's own scroller, and sending brings the chat to its end
// wherever it was read; an echo redrawn later moves only a chat already there.
func TestPaneEchoScroll(t *testing.T) {
	t.Parallel()
	html, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`<div class="viewer chatbg">\s*<div class="thread" id="thread"[^>]*></div>\s*<div class="pane-echo" id="pane-echo" hidden></div>\s*<div class="run-line" id="d-run" hidden>.*</div>\s*</div>`).Match(html) {
		t.Error("#pane-echo, then #d-run, must follow #thread in the same .viewer.chatbg (scroller)")
	}
	js := filepath.Join(t.TempDir(), "app.js")
	if err := os.WriteFile(js, AppJS(), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := runNodeScript(t, ".", askFoldPrelude+`
const th = { childElementCount: 3, _restore: { scrollTop: 40 }, near: false };
const box = { _echoBound: true, querySelectorAll: () => [] };
const sticks = [];
const ctx = { $: (s) => (s === "#thread" ? th : box), view: "pane", current: "p1", curMode: () => "chat", find: () => ({}), actsOf: () => ({ echo: true }),
  paneEchoes: new Map(), echoSeen: "", threadMsgs: () => [], turnAt: () => -1, setTimeout: () => 0, clearTimeout() {}, PANE_ECHO_TTL_MS: 0, tx, esc,
  nearBottom: (el) => el.near, stick: (el, was) => { sticks.push(was); if (was) el.near = true; }, pruneEchoes() {},
  paneEchoItems: () => (ctx.paneEchoes.get(ctx.current)?.items || []).map((it) => ({ text: it.text, item: it, st: "sending" })),
  syncRunLine() {}, runUnsent() {}, syncExpandedPrompts() {}, parseUserParts: (text) => ({ text, hasBubbleContent: true }), renderUserAttachments: () => "", renderWorkerUserBubble: (p) => p.text, echoStateHTML: () => "" };
ctx.sessCardOf = () => null;
const F = load(ctx, ["echoPaneSend", "drawPaneEcho", "echoBubbleHTML", "dropPaneEcho", "followSentChat", "showChatTail"]);
const send = () => new Promise(() => {});
F.echoPaneSend("p1", "hi", send);
assert.deepEqual([th.near, th._restore, box.hidden], [true, null, false], "sent while reading up: the chat goes to its end, its place to return to dropped");
th.near = false;
sticks.length = 0;
F.drawPaneEcho();
assert.deepEqual(sticks, [false], "redrawn while reading up: the chat stays where it is read");
th.near = true;
th._restore = { scrollTop: 40 };
F.drawPaneEcho();
assert.equal(sticks.at(-1), false, "a chat about to go back to where it was read is left to that");
th.near = false;
sticks.length = 0;
F.echoPaneSend("p1", "/compact", send);
assert.deepEqual([sticks, ctx.paneEchoes.get("p1").items.length], [[true], 1], "a slash command goes to the end too, without an echo");
th.near = false;
th._restore = null;
F.echoPaneSend("p2", "first task", send, true);
assert.equal(th.near, false, "a launch's first task moves no other chat");
// The box answered steps aside while its answer shows here (CSS); that refused, it is back and answers again.
const held = [{ disabled: true }, { disabled: true }];
th.querySelectorAll = (s) => (s === ".ask-card[data-next].open button" ? held : []);
F.echoPaneSend("p1", "提交", () => Promise.reject(new Error("refused"))).then(() => assert.fail("sent"), (err) => {
  assert.equal(err.message, "refused");
  assert.ok(held.every((b) => !b.disabled) && ctx.paneEchoes.get("p1").items.length === 1);
});

// One the Hub queued after all shows there, not here (12j).
F.echoPaneSend("p3", "排队", async () => ({ queued: "op" }), true).then(() => assert.equal(ctx.paneEchoes.has("p3"), false));

// What a waiting message says and offers: both agents take it once their step ends; Codex's send-now ends the turn, and says so.
const st = { tx, esc, current: "p1", find: () => ({ kind: st.kind }), echoBusy: new Set(), paneQueues: new Map(), echoCan: {} };
const S = load(st, ["echoStateHTML"]);
const says = (kind, can, ...a) => { st.kind = kind; st.echoCan = can; return S.echoStateHTML(...a).replace(/<[^>]*>/g, "|"); };
assert.equal(says("claude", { now: true, back: true }, { st: "queued" }, true, false), "当前步骤结束后送达|立即发送||撤回|");
assert.equal(says("codex", { now: true, back: false }, { st: "waiting" }, true, false), "当前步骤结束后送达|打断并发送|");
assert.equal(says("codex", { now: true, back: false }, { st: "waiting" }, true, true), "当前步骤结束后送达|打断并全部发送|");
assert.equal(says("codex", { now: false, back: false }, { st: "waiting" }, true, false), "已送出，等待接收", "nothing on its screen says when");
assert.equal(says("claude", { now: true, back: true }, { st: "waiting" }, true, false), "已送出，等待接收|立即发送|", "its queue does not list it");
`, js); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
