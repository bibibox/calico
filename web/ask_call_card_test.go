package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A dialog the Hub says the meaning of reads by that alone, whoever asks: the
// agent's reason is the title, the command keeps its lines, and each choice
// reads by what it does. Any other dialog shows its terminal's words. The live
// card and the to-do queue show one alike.
func TestAskCallCard(t *testing.T) {
	t.Parallel()
	js := filepath.Join(t.TempDir(), "app.js")
	if err := os.WriteFile(js, inlinedAppJS(t), 0o600); err != nil {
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
	card := string(src[strings.Index(string(src), "function askTitle("):strings.Index(string(src), "function submitAskFreeform(")])
	for _, own := range []string{"Claude", "Codex", "codex", "claude", "Yes", "source ==="} {
		if strings.Contains(regexp.MustCompile(`(?m)//.*$`).ReplaceAllString(card, ""), own+" ") || strings.Contains(card, `"`+own) {
			t.Errorf("the card knows an agent by %q: that belongs to its adapter in the Hub", own)
		}
	}
	keys := regexp.MustCompile(`"(calico\.ask\w+)"`).FindAllStringSubmatch(card, -1)
	if len(keys) < 20 {
		t.Fatalf("only %d phrases", len(keys))
	}
	seen := map[string]bool{}
	for _, k := range keys {
		if n := strings.Count(string(i18n), `"`+k[1]+`":`); n != 2 && !seen[k[1]] {
			t.Errorf("i18n key %s must appear once in zh and once in en, got %d", k[1], n)
		}
		seen[k[1]] = true
	}
	script := askFoldPrelude + `
const cut = (a, b) => src.slice(src.indexOf(a), src.indexOf(b));
const ctx = { esc, tx, showRaw: false, loginAuthHintHTML: () => "", nearBottom: () => true, stick: () => {} };
vm.createContext(ctx);
vm.runInContext(cut("const CJK = /", "// Under the router's dialog, where the Hub says") + ["askHTML", "askTicks", "askFreeformHTML", "askBodyHTML", "toggleAskFull", "stopKindLabel", "pendingItemMeta", "pendingKindOf"].map(extractFn).join("\n")
  + "\n;globalThis.__t = { readDialog, askChoiceSaid, askHTML, askFreeformHTML, askOptsHTML, askBodyHTML, toggleAskFull, pendingItemMeta };", ctx);
const T = ctx.__t;
const waits = (html) => html.match(/class="(dot[^"]*)".*?ask-wants">([^<]*)/).slice(1).join(" ");
const cmd = { id: "d", question: "q", call: { kind: "command", detail: "ls" } };
assert.equal(waits(T.askHTML(cmd, "w")), "dot blocked 等你批准运行命令");
assert.equal(waits(T.askHTML(cmd, "w", false, "router")), "dot blocked is-router 等 Calico 处理");
assert.equal(waits(T.askHTML({ id: "d", question: "Quota limit reached" }, "w", false, "quota")), "dot blocked is-quota 额度已满");
assert.deepEqual(["", "router", "quota"].map((stop) => { const m = T.pendingItemMeta({ kind: "ask", who: "w", stop }); return m.kind + "/" + m.tone + "/" + m.actionLabel; }),
  ["ask//终端审批", "ask/router/等 Calico 处理", "ask/quota/额度已满"]);
const why = "沙箱读不到服务状态。可以只读查询演示服务的规则吗？不改动配置。";
const lines = Array.from({ length: 12 }, (_, i) => "curl http://127.0.0.1/rules?page=" + i);
const choices = [{ label: "Yes, proceed (y)", act: "allow" }, { label: "x", act: "always", for: "prefix", what: "curl <b>" }, { label: "No", act: "refuse" }];
const ask = (call, more) => T.askHTML({ id: "d1", question: "Reason: x\n\n$ y", choices, ...(call && { call }), ...more }, "any agent");
const buttons = (html) => [...html.matchAll(/<button[^>]*class="pq-opt[^"]*"[^>]*>(?:<span>)?([^<]*)/g)].map((m) => m[1]);

let html = ask({ kind: "command", reason: why, detail: lines.join("\n"), note: "One\nTwo" });
assert.ok(html.includes('<div class="q">' + why + "</div>"), "the whole reason is the title");
assert.ok(html.includes('<pre class="ctx-code is-long">' + esc(lines.join("\n")) + "</pre>"), "each line of the command");
assert.match(html, /data-ask-full>显示全部 12 行<\/button><button type="button" class="ask-less" data-ask-full>收起</);
assert.ok(html.includes("<p>One</p><p>Two</p>") && html.includes("等你批准运行命令"));
assert.ok(!html.includes("Reason: x") && !html.includes("data-raw"), "not the terminal's text too, nor a way to one there isn't");
assert.deepEqual(buttons(html), ["允许", "允许，以后不再询问以 " + esc("curl <b>") + " 开头的命令", "拒绝"], "Esc is the refusal there already");
assert.deepEqual([...html.matchAll(/data-choice="(\d)"/g)].map((m) => m[1]), ["0", "1", "2"], "each still answers by its place");
assert.ok(ask({ kind: "command", detail: "ls" }, { screen: "$ ls" }).includes("data-raw"));

for (const [call, title, wants] of [
  [{ kind: "command", detail: "ls what?" }, "允许运行这个命令吗？", "等你批准运行命令"],
  [{ kind: "write", what: "a <b>.txt", detail: "+ x" }, "允许新建 a <b>.txt 吗？", "等你批准修改文件"],
  [{ kind: "write", what: "a.txt", over: true, detail: "+ x" }, "允许覆盖 a.txt 吗？", "等你批准修改文件"],
  [{ kind: "edit", what: "a.go", detail: "+ x" }, "允许修改 a.go 吗？", "等你批准修改文件"],
  [{ kind: "edit", detail: "/a\n/b" }, "允许这样修改文件吗？", "等你批准修改文件"],
  [{ kind: "tool", what: "mcp__db__query", detail: "{}" }, "允许使用 mcp__db__query 吗？", "需要你确认"],
  [{ kind: "", detail: "PY", cut: true }, "要继续吗？", "可能不完整"],
]) {
  html = ask(call);
  assert.ok(html.includes('<div class="q">' + esc(title) + "</div>") && html.includes(wants), title);
}
// Only a part shows: it can be refused, not allowed, also once the page has said its pane takes answers.
const offs = (h) => opts2(h).map((b) => /data-off/.test(b));
const opts2 = (h) => h.match(/<button[^>]*data-choice[^>]*>/g);
html = ask({ kind: "command", detail: "PY", cut: true });
assert.deepEqual(offs(html), [true, true, false]);
assert.deepEqual(opts2(html).map((b) => b.includes(" disabled")), [true, true, false]);
assert.deepEqual(offs(ask({ kind: "command", detail: "PY" })), [false, false, false]);
const pq = (off) => ({ disabled: false, hasAttribute: (k) => k === "data-off" && off }), btns = [pq(true), pq(false)];
const { syncAskActs } = load({}, ["syncAskActs"]);
syncAskActs({ querySelectorAll: () => btns }, true);
assert.deepEqual(btns.map((b) => b.disabled), [true, false]);
// Words refuse a request where its agent takes them, and only there.
assert.ok(ask({ kind: "command", detail: "ls" }, { freeform: true }).includes("写下理由") && !ask({ kind: "command", detail: "ls" }).includes("ask-freeform"));
assert.equal(T.askChoiceSaid({ label: "Yes, a new kind", act: "always", for: "later" }), "Yes, a new kind", "one it has no words for keeps its own");

// No call: the terminal's text and the agent's own words.
html = ask(null, { question: "Pick a color?", screen: "Pick", choices: [{ text: "1", label: "No" }] });
assert.ok(html.includes('<div class="q">Pick a color?</div>') && html.includes("需要你确认"));
assert.deepEqual(buttons(html), ["No", "Esc 取消"]);

// The to-do queue shows the same body and buttons, not the agent's reason alone.
const env = { esc, tx, actsOf: () => ({ approve: true }), find: (pane_id) => pane_id === "local-s" ? { pane_id, backend: "codex" } : { pane_id }, askShowing: (a) => a?.interaction?.id || "", askOptsHTML: T.askOptsHTML, askFreeformHTML: T.askFreeformHTML, askBodyHTML: T.askBodyHTML, readDialog: T.readDialog };
const Q = load(env, ["renderPendingAskActions", "askQueueNote", "canViewTerminal", "askTicks", "askDraftKey", "askUnsent"]);
const row = (call, more) => Q.renderPendingAskActions({ paneId: "w1:p1", who: "x", summary: why, choices, asking: { id: "d1", interaction: { id: "i1" }, choices, ...(call && { call }) }, ...more });
const opts = (h) => h.match(/<button[^>]*data-choice[\s\S]*?<\/button>/g);
assert.deepEqual(opts(row({ kind: "command", detail: "rm" })), opts(ask({ kind: "command", detail: "rm" })), "one look");
assert.ok(row({ detail: "rm -r <x>\nls" }).includes('<pre class="ctx-code">' + esc("rm -r <x>\nls") + "</pre>") && !row(null).includes("<pre"));
assert.ok(!row({ detail: "x" }).includes("可能不完整") && row({ detail: "x", cut: true }).includes("可能不完整"));
assert.ok(row({ detail: "x", note: "Environment: build box\nDangerous rm" }).includes("<p>Environment: build box</p><p>Dangerous rm</p>"), "where it runs, and its warnings");
assert.ok(row({ detail: "x", note: "⚠ It will block this request in 1:36, to avoid holding up" }).includes("<p>⚠ It will block this request</p>"), "no time left there, which would stand still");
assert.ok(opts(row({ detail: "x" }, { sending: true })).every((b) => b.includes(" disabled")));
assert.ok(row({ detail: "x" }).includes("data-term"), "a legacy terminal is still reachable");
assert.ok(!row({ detail: "x" }, { paneId: "local-s" }).includes("data-term"), "a terminal-free session opens in chat");
assert.match(extractFn("renderPendingBar"), /p\.asking\?\.call \? \{ \.\.\.p\.asking\.call, note: askQueueNote/, "an open queue is drawn again as these change");

// A choice that is an input box shows as one, in the card and the queue, never as a button; the others keep their place.
const typing = { freeform: true, choices: [{ label: "Red" }, { label: "Type something else", act: "type", current: true }, { label: "Next" }] };
const typeRow = (more) => Q.renderPendingAskActions({ paneId: "w1:p1", who: "x", choices: typing.choices, asking: { id: "d1", interaction: { id: "i1" }, ...typing }, ...more });
for (const h of [ask(null, { question: "Pick?", ...typing }), typeRow()]) {
  assert.deepEqual([...h.matchAll(/class="pq-opt([^"]*)" data-choice="(\d)"/g)].map((m) => m[1] + m[2]), [" is-primary0", "2"]);
  assert.ok(!h.includes("Type something") && h.includes('placeholder="输入你的回答…"') && h.includes("data-ask-send"));
}
assert.ok(ask(null, { question: "Pick?", ...typing }).includes('data-ask-ticks=""'));
const ticked = { question: "大小？", choices: [{ label: "[✔] 大" }, { label: "[ ] Type something else", act: "type" }, { label: "Submit" }] };
assert.ok(ask(null, ticked).includes('data-ask-ticks="' + esc("大小？ [ ] 大 [ ] Type something else Submit") + '"'), "its card tells a tick from another question");
// Handing it in with words typed and not sent would lose them; ticking, or a question with one answer, goes on.
assert.deepEqual([[ticked, 2, " 中号"], [ticked, 2, " "], [ticked, 0, "中号"], [typing, 0, "中号"]].map((v) => !!Q.askUnsent(...v)), [true, false, false, false]);
assert.match(typeRow({ sending: true }), /<input[^>]* disabled><button type="button"[^>]* disabled>/);
assert.ok(!typeRow().includes("<form"), "the queue sits in the composer's form: one inside is dropped, and Enter would send the composer");
assert.ok(!row({ detail: "x" }, {}).includes("ask-freeform") && !row(null).includes("ask-freeform"));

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
  // The queue's buttons answer the dialog their row is drawn for, not one that took its place.
  const now = { id: "d1", key: "d1/k1", interaction: { id: "i1" }, choices, call: { detail: "ls" } }, sent = [], said = [];
  const P = load({ ...env, pendingOpen: true, view: "", askSending: new Map(), ASK_SEND_HOLD_MS: 1, globalAskDrafts: new Map(), setTimeout: () => 0,
    todoAsks: () => ({ asks: [{ pane_id: "w1:p1", ask: now }] }), toast: (m) => said.push(m), askAnswerError: (e) => e.code, api: async (u, o) => { sent.push(o.body); } },
    ["renderPendingAskActions", "askQueueNote", "canViewTerminal", "answerAsk", "answerPendingAsk", "pqWrapClick", "askTicks", "askDraftKey", "askUnsent"]);
  const drawn = P.renderPendingAskActions({ paneId: "w1:p1", who: "x", summary: why, choices, asking: { ...now } });
  const at = (k) => new RegExp("data-ask-" + k + '="([^"]*)"').exec(drawn)[1].replace(/&#47;/g, "/");
  const rowEl = { dataset: { askPane: at("pane"), askId: at("id"), askInteraction: at("interaction") }, classList: { toggle: (c) => said.push(c) } };
  const click = async (hit, el) => { P.pqWrapClick({ preventDefault() {}, stopPropagation() {}, target: { closest: (s) => s === "[data-ask-pane]" ? rowEl : s.includes(hit) ? el : null } }); await new Promise((r) => setImmediate(r)); };
  await click("[data-choice]", { dataset: { choice: "2" } });
  assert.deepEqual(JSON.parse(JSON.stringify([sent, said])), [[{ pane: "w1:p1", id: "d1/k1", interaction: "i1", choice: 2 }], []]);
  await click("[data-ask-full]", {});
  assert.deepEqual([sent.length, said.splice(0)], [1, ["is-full"]], "show all answers nothing");
  // Words typed in its row answer it alike; none do nothing.
  const on = {}, field = { value: "  都留着 " }, W = load({ _pqBound: false, document: { addEventListener() {} }, $: () => ({ addEventListener: (k, f) => { on[k] = f; } }),
    answerPendingAsk: (...a) => said.push(a) }, ["bindPendingQueueEvents", "pqWrapClick", "sendPendingAskText", "isIMEComposing"]);
  W.bindPendingQueueEvents();
  const typedRow = { dataset: rowEl.dataset, querySelector: () => field };
  let kept = 0;
  const enter = (more) => on.keydown({ key: "Enter", preventDefault: () => kept++, target: { matches: () => true, closest: () => typedRow }, ...more });
  enter({ isComposing: true });
  assert.deepEqual([said.length, kept], [0, 1], "an Enter that picks a Chinese word sends nothing, here or in the composer");
  enter();
  on.click({ preventDefault() {}, stopPropagation() {}, target: { closest: (s) => s === "[data-ask-pane]" ? typedRow : s === "[data-ask-send]" ? {} : null } });
  field.value = " ";
  enter();
  assert.equal(kept, 3);
  assert.deepEqual(JSON.parse(JSON.stringify(said.splice(0))), Array(2).fill(["w1:p1", null, "", "d1/k1", "i1", "都留着"]));
  now.key = "d1/k2";
  await click("[data-choice]", { dataset: { choice: "2" } });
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
