package web

import "testing"

// How a personal Claude Code turn ended, away from its chat: its sidebar row
// says the recap's first sentence at rest, and that it waits on me while its box
// does, all else in the row as before; the composer suggests
// nothing beside a box that asks; another transcript leaves no old proposals.
func TestWrapUpBeyondItsChat(t *testing.T) {
	t.Parallel()
	code := cutJS(t, "02-sidebar-routing.js", "  function formatSidebarTodo(", "  // Custom alias first") +
		cutJS(t, "02-sidebar-routing.js", "  function herdStateOf(", "  let sideRenderedOnce") +
		cutJS(t, "06a-pending-queue.js", "  function stopKind(", "  // Dialogs a and b read alike") +
		cutJS(t, "12b-agent-chat-stream.js", "  function resetChat(", "  // Next-line suggestion") +
		cutJS(t, "12b-agent-chat-stream.js", "  function doneTurn(", "  function paneSuggester(") +
		cutJS(t, "11-chat-feed.js", "  const chatFeeds = ", "  function chatFeedPatch(")
	if out, err := runNodeScript(t, "", `
const assert = require("node:assert/strict"), vm = require("node:vm");
const s = () => "", saved = {}, th = {}, es = { on: {}, addEventListener(t, f) { this.on[t] = f; } };
const c = { clearTimeout, ROUTER: "calico", KIND_LABEL: {}, STATUS_LABEL: {}, state: { machines: [] }, esc: (x) => String(x ?? ""), tx: (k, zh) => zh,
  findWorkerForAgent: () => null, machineName: s, renderEngineModelBadge: () => ({ html: "", text: "", tip: "", engineName: "" }), resolveWorkerRunTuple: () => null,
  base: s, tilde: s, title: (v) => v.name, agentLabelOf: s, chatEntries: () => [], computeWorkerThreadMap: () => new Map(),
  effectiveAgentStatus: (v) => v.status, effectiveAgentLastError: s, effectiveAgentRetryCount: () => 0,
  agentTaskSummary: () => ({ short: "老话题", full: "老话题" }), isRedundantWithLabel: () => false, liveCreatedMs: () => 0, fullTime: s, toValidTs: () => 0, formatHHMM24: s,
  isAgentPendingAskVisible: () => true, todoAsks: () => ({ asks: [] }), cleanLabel: String, sessRemindMode: s, remindBellHTML: s, engineGlyph: s, glyph: s, dutyOf: () => null, dutyButtonHTML: s,
  tlHash32: String, store: { get: (k, d) => saved[k] ?? d }, $: () => th, openES: () => es, routeReq: () => ({}) };
for (const f of ["cancelChatDraw", "clearStartupFallback", "stopTlLiveTicker", "cancelBriefAutoCollapse", "clearDetailLive", "clearSessCard", "sessCardOf", "cancelThreadStreamPacer",
  "stopStreamBottomFollow", "cancelThreadScrollPin", "clearEarlierLoadTimers", "ncShowOpening", "drawPaneEcho"]) c[f] = () => {};
vm.createContext(c);
vm.runInContext(process.argv[1], c);

// The sidebar row.
const wrap = { recap: "已改好 v1.2。还没推送。", blocked: true };
const row = (status, w, more) => c.itemSpec({ is_agent: true, name: "mine", pane_id: "w1:p1", status, wrap: w, ...more }).patch;
const line = (...a) => { const p = row(...a); return (p.subHtml ?? p.subText).replace(/<[^>]+>/g, ""); };
assert.equal(line("done", { recap: wrap.recap }), "刚完工 · 已改好 v1.2。", "a next step only offered waits on nothing");
assert.equal(line("idle", { recap: "Built v1.2 here. Not pushed." }), "Built v1.2 here.");
assert.equal(line("idle", { recap: "没有句号" }), "没有句号");
for (const status of ["done", "idle"]) {
  assert.equal(line(status, wrap), "等你回答后才能继续 · 已改好 v1.2。");
  for (const k of ["status", "dotCls", "statusTitle", "itemCls", "cardTitle"]) assert.equal(row(status, wrap)[k], row(status)[k], k + " as before");
}
assert.equal(row("idle", wrap).subTitle, wrap.recap, "all of it in the hover");
const said = (p) => [p.subHtml.replace(/<span class="([^"]+)">([^<]*)<.*/, "$1 $2"), p.dotCls, p.itemCls.match(/is-.*/)[0]];
for (const [more, want] of [[{}, ["sub-attn 等你确认", "dot blocked", "is-blocked"]],
  [{ blocked_kind: "router" }, ["sub-muted 等 Calico 处理", "dot blocked is-router", "is-blocked is-router"]],
  [{ blocked_kind: "quota" }, ["sub-danger 额度已满", "dot blocked is-quota", "is-blocked is-quota"]]]) assert.deepEqual(said(row("blocked", undefined, more)), want, "who a dialog waits for");
assert.deepEqual([row("error").stBadgeText, row("error", undefined, { error_kind: "quota" }).stBadgeText], ["error", "额度已满"]);
for (const [status, more] of [["working"], ["blocked"], ["error"], ["idle", { hub: "mac" }]]) {
  assert.equal(line(status, wrap, more), line(status, undefined, more), status + ": its own line stands");
}

// The composer's suggestion.
const u = (n) => ({ kind: "user", turn_id: "t" + n, text: "q" }), a = (n) => ({ kind: "assistant", turn_id: "t" + n, text: "a", started_at: n });
const ask = (n, name = "wrap_up") => ({ kind: "ask", turn_id: "t" + n, name });
assert.equal(c.doneTurn([u(1), ask(1), a(1)]), "", "the box asks already");
assert.equal(c.doneTurn([u(1), ask(1, "recap"), a(1)]), "t1@1", "a recap asks nothing");
assert.equal(c.doneTurn([u(1), ask(1), ask(1, "recap"), a(1)]), "t1@1", "the turn's last box counts");
assert.equal(c.doneTurn([u(1), ask(1), a(1), u(2), a(2)]), "t2@2", "an older turn's does not");
assert.equal(c.doneTurn([u(1), ask(1, "request_user_input"), a(1)]), "t1@1", "nor a Codex question");

// Another transcript.
const got = [], join = () => c.joinChatFeed({}, "/chat", { draw() {}, tasks: (t) => got.push(t.length) }, "run");
join();
es.on.tasks({ data: '[{"id":"a"}]' });
join();
es.on.reset({ data: "{}" });
join();
assert.deepEqual(got, [1, 1], "a view joining after a reset gets no old cards");
Object.assign(th, { _tasks: { run: "w1:p1|b1", list: [{ id: "a" }] }, _cardsSig: "x" });
c.resetChat();
assert.deepEqual([th._tasks, th._cardsSig], [null, undefined], "nor does a chat emptied for another, or it would draw on every event");
`, code); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
