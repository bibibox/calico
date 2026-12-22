package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A dialog whose call the Hub laid out (askCall): the agent's reason is the
// title, the command keeps its lines, never lends the title a "?", and the
// stock choices read in the page's language. Any other dialog reads as before.
func TestAskCallCard(t *testing.T) {
	t.Parallel()
	js := filepath.Join(t.TempDir(), "app.js")
	if err := os.WriteFile(js, AppJS(), 0o600); err != nil {
		t.Fatal(err)
	}
	i18n, err := os.ReadFile("i18n.js")
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile("js/13-worker-timeline.js")
	if err != nil {
		t.Fatal(err)
	}
	said := string(src[strings.Index(string(src), "function askSaid("):strings.Index(string(src), "function readDialog(")])
	keys := regexp.MustCompile(`"(calico\.ask\w+)"`).FindAllStringSubmatch(said, -1)
	if len(keys) < 14 {
		t.Fatalf("only %d phrases", len(keys))
	}
	for _, k := range append(keys, []string{"", "calico.askCut"}, []string{"", "calico.askWantsRun"}, []string{"", "calico.askWantsEdit"},
		[]string{"", "calico.askShowLines"}, []string{"", "calico.askShowAll"}, []string{"", "calico.askShowLess"}) {
		if n := strings.Count(string(i18n), `"`+k[1]+`":`); n != 2 {
			t.Errorf("i18n key %s must appear once in zh and once in en, got %d", k[1], n)
		}
	}
	script := askFoldPrelude + `
const cut = (a, b) => src.slice(src.indexOf(a), src.indexOf(b));
const ctx = { esc, tx, showRaw: false, loginAuthHintHTML: () => "", nearBottom: () => true, stick: () => {} };
vm.createContext(ctx);
vm.runInContext(cut("const CJK = /", "const LOGIN_AUTH_CARD_RE") + ["askHTML", "askBodyHTML", "toggleAskFull"].map(extractFn).join("\n")
  + "\n;globalThis.__t = { readDialog, askSaid, askChoiceSaid, askHTML, toggleAskFull };", ctx);
const T = ctx.__t;
const why = "沙箱读不到服务状态。可以只读查询演示服务的规则吗？不改动配置。";
const lines = Array.from({ length: 12 }, (_, i) => "curl http://127.0.0.1/rules?page=" + i);
const choices = ["Yes, proceed (y)", "Yes, and don't ask again for commands that start with ` + "`curl`" + ` (p)", "No, and tell Codex what to do differently (esc)"]
  .map((label, i) => ({ text: String(i + 1), label }));
const ask = (call, more) => T.askHTML({ id: "d1", question: "Reason: x\n\n$ y", choices, ...(call && { call }), ...more }, "codex");

let html = ask({ kind: "command", ask: "Would you like to run the following command?", reason: why, detail: lines.join("\n"), note: "One\nTwo" });
assert.ok(html.includes('<div class="q">' + why + "</div>"), "the whole reason is the title");
assert.ok(html.includes('<pre class="ctx-code is-long">' + esc(lines.join("\n")) + "</pre>"), "each line of the command");
assert.match(html, /data-ask-full>显示全部 12 行<\/button><button type="button" class="ask-less" data-ask-full>收起</);
assert.ok(html.includes("<p>One</p><p>Two</p>") && html.includes("等你批准运行命令"));
assert.ok(!html.includes("Reason: x"), "not the terminal's text too");
assert.deepEqual([...html.matchAll(/class="l">([^<]*)</g)].map((m) => m[1]), ["允许", "允许，以后不再询问以 curl 开头的命令", "拒绝，并告诉它该怎么做"]);
assert.deepEqual([...html.matchAll(/data-choice="(\d)"/g)].map((m) => m[1]), ["0", "1", "2"], "each still answers by its place");

html = ask({ kind: "command", ask: "Do you want to proceed?", detail: "ls -l what?" });
assert.ok(html.includes('<div class="q">允许运行这个命令吗？</div>') && html.includes('<pre class="ctx-code">ls -l what?</pre>') && !html.includes("data-ask-full"));
html = ask({ kind: "", ask: "Do you want to proceed?", detail: "PY", cut: true });
assert.ok(html.includes('<div class="q">要继续吗？</div>') && html.includes("只显示了一部分") && html.includes("需要你确认"));
html = ask({ kind: "edit", ask: "Do you want to create a <b>.txt?", detail: "1 x" });
assert.ok(html.includes("允许新建 " + esc("a <b>.txt") + " 吗？") && html.includes("等你批准修改文件"));

// No call: the terminal's text and the agent's own words, as ever.
html = ask(null, { question: "Pick a color?", choices: [{ text: "1", label: "No" }] });
assert.ok(html.includes('<div class="q">Pick a color?</div>') && html.includes('class="l">No<') && html.includes("需要你确认"));
assert.equal(T.askSaid("Yes, and allow this host in the future"), "Yes, and allow this host in the future");
assert.equal(T.askSaid("Yes, and don’t ask again for: cat O’Brien 'x'"), "允许，以后不再询问：cat O’Brien 'x'", "what it allows, to the letter");

// The to-do queue shows the command its buttons answer for, not the agent's reason alone.
const Q = load({ esc, tx, actsOf: () => ({ approve: true }), find: () => ({}), askShowing: () => "i1", askChoiceSaid: T.askChoiceSaid }, ["renderPendingAskActions", "askCallNotes", "askQueueNotes"]);
const row = (call) => Q.renderPendingAskActions({ paneId: "w1:p1", who: "codex", summary: why, choices, asking: { id: "d1", choices, call } });
assert.ok(row({ detail: "rm -r <x>\nls" }).includes('<pre class="pq-ask-call">' + esc("rm -r <x>\nls") + "</pre>"));
assert.ok(!row({ detail: "x" }).includes("只显示了一部分") && row({ detail: "x", cut: true }).includes("只显示了一部分") && !row(null).includes("<pre"));
assert.ok(row({ detail: "x", note: "Environment: build box\nDangerous rm" }).includes(">Environment: build box</div>") && row({ detail: "x", note: "a\nDangerous rm" }).includes(">Dangerous rm</div>"), "where it runs, and its warnings");
assert.ok(row({ detail: "x" }).includes(">允许</button>"));
assert.match(extractFn("renderPendingBar"), /p\.asking\?\.call \? \[p\.asking\.call\.detail, askQueueNotes\(p\.asking\.call\)\]/, "an open queue is drawn again as these change");
assert.ok(/this request<\/div>/.test(row({ detail: "x", note: "⚠ Claude Code will automatically block this request in 1:36, to avoid holding up" })), "no time left there, which would stand still");

// A card names all its dialog shows, where the Hub told that; dialogs alike in their last lines only are two.
assert.match(ask({ detail: "x" }, { key: "d1/k1" }), /data-ask-id="d1&#47;k1"|data-ask-id="d1\/k1"/);
const { sameDialog } = load({}, ["sameDialog"]);
assert.deepEqual([sameDialog({ id: "a", key: "a/1" }, { id: "a", key: "a/2" }), sameDialog({ id: "a", key: "a/1" }, { id: "a", key: "a/1" }), sameDialog({ id: "a" }, { id: "a", key: "a/2" }), sameDialog({ id: "a" }, undefined)],
  [false, true, true, false]);

// An answer that did nothing leaves its card open to another; one taken, or another request's by then, does not.
(async () => {
  const S = load({ setTimeout: (f) => f() }, ["askSettled"]);
  const settle = async (took, moved) => {
    const card = { dataset: { askId: "d1", askInteraction: "i1", busy: "1" }, style: {} };
    let drawn = 0;
    S.askSettled(Promise.resolve(took), card, () => drawn++);
    if (moved) card.dataset.askInteraction = "i2";
    await new Promise((r) => setImmediate(r));
    return [card.dataset.busy, drawn];
  };
  // The queue's buttons answer the dialog they are drawn for, not one that took its place.
  const now = { id: "d1", key: "d1/k1", interaction: { id: "i1" }, choices, call: { detail: "ls" } }, sent = [], said = [];
  const P = load({ esc, tx, choices, actsOf: () => ({ approve: true }), find: () => ({}), askChoiceSaid: T.askChoiceSaid, view: "", askSending: new Map(), ASK_SEND_HOLD_MS: 1, setTimeout: () => 0,
    todoAsks: () => ({ asks: [{ pane_id: "w1:p1", ask: now }] }), toast: (m) => said.push(m), askAnswerError: (e) => e.code, api: async (u, o) => { sent.push(o.body); } },
    ["renderPendingAskActions", "askCallNotes", "askQueueNotes", "askShowing", "answerAsk", "answerPendingAsk"]);
  const drawn = P.renderPendingAskActions({ paneId: "w1:p1", who: "codex", summary: why, choices, asking: { ...now } });
  const at = (k) => new RegExp("data-pq-ask-" + k + '="([^"]*)"').exec(drawn)[1].replace(/&#47;/g, "/");
  const click = () => P.answerPendingAsk("w1:p1", "2", "", at("id"), at("int"));
  await click();
  assert.deepEqual(JSON.parse(JSON.stringify([sent, said])), [[{ pane: "w1:p1", id: "d1/k1", interaction: "i1", choice: 2 }], []]);
  now.key = "d1/k2";
  await click();
  assert.deepEqual([sent.length, said.length], [1, 1], "its first lines changed");
  assert.deepEqual([await settle(false), await settle(true), await settle(false, true)], [[undefined, 1], ["1", 1], ["1", 1]]);
})().catch((e) => { console.error(e); process.exit(1); });

// Show all is the page's own, and goes with its request.
const set = new Set(["ask"]);
const card = { classList: { toggle: (c, on = !set.has(c)) => { on ? set.add(c) : set.delete(c); return on; }, contains: (c) => set.has(c) } };
T.toggleAskFull({ closest: () => card });
assert.ok(set.has("is-full"));
T.toggleAskFull({ closest: () => card });
assert.ok(!set.has("is-full"));
assert.match(extractFn("patchAskCardInPlace"), /if \(moved\) \{[^}]*toggle\("is-full", false\)/);
for (const start of ['$("#live").addEventListener("click"', 'wdLiveEl?.addEventListener("click"']) {
  const i = src.indexOf(start);
  assert.match(src.slice(i, src.indexOf("answerLiveChoice", i)), /hasAttribute\("data-ask-full"\)\) \{ toggleAskFull\(/, start);
}
`
	if out, err := runNodeScript(t, ".", script, js); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
