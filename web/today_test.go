package web

import (
	"strings"
	"testing"
)

func runTodayScript(t *testing.T, script string) {
	t.Helper()
	if out, err := runNodeScript(t, "", "const assert = require(\"node:assert/strict\");\n"+script); err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("today: %v\n%s", err, out)
	}
}

// Today over the chat: a topic takes its place and gives it back where it was left; the main tab, Escape and a message
// sent leave it for good; a page that can't load it goes back to the chat.
func TestTodayInAndOut(t *testing.T) {
	t.Parallel()
	runTodayScript(t, `
const calls = [], shown = [];
const el = (id) => els[id] ||= { id, hidden: true, scrollTop: 0, cls: new Set(), classList: { toggle: (c, on) => els[id].cls[on ? "add" : "delete"](c) }, querySelector: () => null };
const els = {}, $ = (s) => el(s.slice(1)), tx = (k, zh) => zh;
const location = { hash: "#/calico" }, steps = [];
const pushHash = (h) => { steps.push(h); location.hash = h; };
var activeThreadRoot = null, pendingTopicSwitch = null, _topicFilterSavedMainPos = null, pendingUnreadAnchorOnVisible = true, _todayApi = null, sup = {}, readCursorId = "", ready = true, fail = null;
const api = { showToday: (top) => shown.push(todayDate + "@" + top), refreshToday: (s) => calls.push("refresh") };
const mountAppTodayIfRegistered = () => (ready ? (_todayApi = api) : null), ensureAppTodayLoaded = () => (fail ? Promise.reject(fail) : Promise.resolve(_todayApi = api));
const syncTopicStageUI = () => { calls.push("ui:" + syncTodayPane()); }, exitTopicFilter = (o) => { clearPendingTopicSwitch(); assert(o.skipHash && todayOpen); activeThreadRoot = null; syncTopicStageUI(); };
const renderSuper = () => calls.push("chat drawn, covered: " + todayOpen);
const clearPendingTopicSwitch = (o) => { if (pendingTopicSwitch) { pendingTopicSwitch = null; syncTopicStageUI(); if (o?.cancel && o.rerender !== false) renderSuper(); } }, _tfShownTarget = () => ({}), _tfResolveDir = () => "next", playTfAnim = () => {}, snapCalicoStickBottom = () => calls.push("bottom"), flushPendingUnreadAnchor = () => pendingUnreadAnchorOnVisible && (calls.push("unread"), !(pendingUnreadAnchorOnVisible = false));
const toast = (m) => calls.push(m), lazyFailText = (e, m) => m, todoSig = () => "", topicReadsSig = () => "";
`+projJSCut(t, "17b-today-stub.js", "  var todayOpen", "")+`
const topic = (root) => { activeThreadRoot = root; syncTopicStageUI(); location.hash = "#/calico?topic=" + root; }; // as commitTopicFilter does
openToday();
assert.deepEqual([location.hash, todayPane.hidden, shown.at(-1)], ["#/calico?view=today", false, "@0"]);
todayPane.scrollTop = 480;
topic("e9");
assert.deepEqual([todayOpen, todayPane.hidden], [false, true], "one of the two shows");
openToday("", { skipHash: true }); // Back
assert.deepEqual([activeThreadRoot, shown.at(-1)], [null, "@480"], "where it was left");
topic("e9");
assert.equal(_todayPlace.root, "e9", "Escape there leads back");
topic(null); topic("e9");
assert.equal(_todayPlace.root, "", "not once it was left and opened from the main chat");
pendingTopicSwitch = { rootId: "e12" };
openToday();
assert.deepEqual([todayOpen, activeThreadRoot], [true, null], "whatever was on its way");
closeToday({ skipHash: true });
pendingTopicSwitch = { rootId: "e12" }; calls.length = 0;
openToday("", { skipHash: true });
assert.deepEqual(calls.filter((c) => c.startsWith("chat")), ["chat drawn, covered: true"], "what came while the topic loaded is not taken for read");
_topicFilterSavedMainPos = { atBottom: false }; pendingUnreadAnchorOnVisible = true;
topic("e9");
assert.deepEqual([_topicFilterSavedMainPos, pendingUnreadAnchorOnVisible], [null, false], "the chat comes back at what came under Today");
pendingUnreadAnchorOnVisible = true; _todayPlace = null;
openToday("2026-12-26");
assert.deepEqual([steps.at(-1), shown.at(-1)], ["#/calico?view=today&date=2026-12-26", "2026-12-26@0"], "another day starts at its top");
todayPane.scrollTop = 90;
calls.length = 0;
closeToday({ away: true });
assert.deepEqual([location.hash, calls], ["#/calico", ["ui:false"]], "a message finds its own place");
assert.equal(pendingUnreadAnchorOnVisible, false, "the unread don't pull the chat away from it");
openToday("2026-12-26", { skipHash: true });
assert.equal(shown.at(-1), "2026-12-26@90");
pendingUnreadAnchorOnVisible = true; calls.length = 0;
closeToday();
assert.deepEqual(calls, ["ui:false", "unread"], "what came meanwhile is shown first");
closeToday();
assert.equal(steps.filter((h) => h === "#/calico").length, 2, "closed already");
openToday("2026-12-26"); closeToday(); openToday("9999-99-99");
assert.deepEqual([shown.at(-2), shown.at(-1), location.hash], ["2026-12-26@0", "@0", "#/calico?view=today"]);
refreshToday("a"); closeToday(); const n = calls.length; refreshToday("b");
assert.equal(calls.length, n, "nothing is asked while it is closed");
closeToday(); ready = false; fail = new Error("down");
openToday();
setTimeout(() => {
  assert.deepEqual([todayOpen, location.hash, calls.includes("「今日」加载失败，请重试")], [false, "#/calico", true]);
  process.stdout.write("ok");
}, 5);
`)
}

// The chat under Today is still at its end when messages came below it, so that coming back by way of another page shows
// them first; and the address stays Today's when a topic it was to open is gone.
func TestTodayOverTheChat(t *testing.T) {
	t.Parallel()
	runTodayScript(t, `
let todayOpen = true, pendingUnreadAnchorOnVisible = true, activeThreadRoot = null, _topicFilterHashSynced = true;
const AT_BOTTOM_PX = 24, readCursorId = "e4", calicoInitialAnchor = null, activeCalicoRestore = null, scrollByIdx = new Map(), scrollByRoute = new Map(), navCur = 0, extCur = null, current = null, view = "calico";
const sc = { clientHeight: 700, scrollHeight: 5000, scrollTop: 2000 }, viewScroller = () => sc, routeKeyFor = () => "calico", captureCalicoAnchor = () => ({ anchorId: "e9", anchorOffset: 3 });
const location = { hash: "#/calico?topic=gone" }, replaceHash = (h) => { location.hash = h; }, pushHash = replaceHash, isEntryId = (id) => /^e\d+$/.test(id || ""), todayHash = () => "#/calico?view=today&date=2026-12-26";
`+projJSCut(t, "02-sidebar-routing.js", "  function captureViewScroll(", "  function restoreSimpleScroll(")+projJSCut(t, "17-topic-view.js", "  function syncTopicFilterHash(", "  function setNbLoading(")+`
assert.equal(captureViewScroll().atBottom, true);
pendingUnreadAnchorOnVisible = false;
assert.deepEqual([captureViewScroll().atBottom, captureViewScroll().anchorId], [false, "e9"], "a chat scrolled up keeps its place");
syncTopicFilterHash("");
assert.equal(location.hash, "#/calico?view=today&date=2026-12-26");
todayOpen = false; syncTopicFilterHash("");
assert.equal(location.hash, "#/calico");
process.stdout.write("ok");
`)
}

// What waits on the human keeps the Hub's order, with what only the page knows: a card settled here is gone at once, a
// dialog follows the pending bar, and a session outside herdr comes after the dialogs that wait for the human.
func TestTodayNeeds(t *testing.T) {
	t.Parallel()
	runTodayScript(t, `
const unifiedPendingQueue = () => [{ id: "ask:p1", kind: "ask", who: "续签证书" }, { id: "ask:p3", kind: "ask", who: "修游标" }, { id: "e5", kind: "opt" }];
const optimisticallyResolved = (p) => p.id === "e6", chatEntries = () => [], computeReplyThreads = () => ({}), pendingItemMeta = (p) => ({ kind: p.kind, who: p.who });
let visibleExt = [{ id: "x1", live: true, status: "blocked" }, { id: "x2", live: true, status: "working" }, { id: "x3", live: false, status: "blocked" }];
const buildCalicoSessionFilter = () => ({ visibleExt });
`+projJSCut(t, "17b-today-view.js", "  function todayNeeds(", "  function needRow(")+`
const ask = (n, k) => ({ id: "ask:p" + n, kind: "ask", pane_id: "p" + n, ...(k ? { blocked_kind: k } : {}) });
const d = { is_today: true, needs: [ask(1), ask(2), { id: "e5", kind: "opt" }, { id: "e6", kind: "opt" }, ask(3, "router"), { id: "e7", kind: "check" }] };
const ids = () => todayNeeds(d).map((p) => p.id);
assert.deepEqual(ids(), ["ask:p1", "x:x1", "e5", "ask:p3", "e7"]);
assert.equal(todayNeeds(d)[0].meta.who, "续签证书");
visibleExt = []; assert.deepEqual(ids(), ["ask:p1", "e5", "ask:p3", "e7"]);
d.is_today = false; d.needs = []; visibleExt = [{ id: "x1", live: true, status: "blocked" }]; assert.deepEqual(ids(), [], "a past day has none");
process.stdout.write("ok");
`)
}

// A row of the Hub's own (event) is no message to answer: it has no quote button. A failed worker's row says why.
func TestTodayRecentRow(t *testing.T) {
	t.Parallel()
	runTodayScript(t, `
const esc = (s) => s, tx = (k, zh) => ({ "today.err.quota": "额度用完了", "today.err.unknown": "出错了" })[k] || zh, plainLine = (s) => s || "", locEv = (s) => "ev:" + s, tdIcon = () => "", STATUS_LABEL = { working: "工作中" };
`+projJSCut(t, "17b-today-view.js", "  const tdRow = ", "  // What waits on the human")+projJSCut(t, "17b-today-view.js", "  const tdErrText", "  const doneRow")+`
const html = recentRow({ title: "发布", status: "running", time: "18:39", summary: "在跑" });
assert.match(html, /td-quote.*工作中|工作中.*td-quote/s);
const ev = recentRow({ title: "提醒：喝水", status: "unread", event: "reminder" });
assert(ev.includes("ev:提醒：喝水") && !ev.includes("td-quote"));
assert.match(recentRow({ title: "迁移", status: "attn", summary: "上一句", error_kind: "quota" }), /td-sum">额度用完了</);
assert.match(recentRow({ title: "迁移", status: "attn", error_kind: "new_kind" }), /td-sum">出错了</);
process.stdout.write("ok");
`)
}

// Asking the Hub: a late answer never lands on another day, a link that names the current day is the current day, one
// request answers a burst of changes, and the day turns over when the Hub's does.
func TestTodayAsksTheHub(t *testing.T) {
	t.Parallel()
	runTodayScript(t, `
const __S = { todayOpen: true, todayDate: "" }, tdDays = new Map(), apiEtags = new Map([["today:", "old"]]), asked = [], timers = [];
let tdSeq = 0, tdFailed = false, tdNext = 0, tdPlace = -1, tdSig = "", tdSoon = 0, drawn = [], hash = "";
const setTimeout = (f, ms) => timers.push({ f, ms }), clearTimeout = () => {}, fire = () => timers.pop().f();
const api = (url, o) => new Promise((ok, no) => asked.push({ url, ok, no, etag: apiEtags.get(o.etagKey) }));
const drawToday = () => drawn.push([__S.todayDate, tdDays.get(__S.todayDate)?.n, tdFailed]), replaceHash = (h) => { hash = h; }, todayHash = () => "#today" + __S.todayDate;
`+projJSCut(t, "17b-today-view.js", "  async function loadToday(", "  // ── Clicks")+`
const settle = () => new Promise((r) => setImmediate(r)), now = Date.now(), last = () => drawn.at(-1);
const day = (n, o = {}) => ({ date: "2026-12-27", is_today: true, ends_at: new Date(now + 3e5).toISOString(), n, ...o });
(async () => {
  showToday(0);
  assert.deepEqual([asked[0].url, asked[0].etag], ["/api/super/today", undefined], "no 304 for a day it doesn't have");
  __S.todayDate = "2026-12-26"; showToday(0);
  asked[1].ok({ date: "2026-12-26", n: 26 }); await settle();
  asked[0].ok(day(1)); await settle();
  assert.deepEqual([last(), tdDays.get("").n], [["2026-12-26", 26, false], 1], "the late answer is kept, not shown");
  refreshToday("s1"); assert.equal(timers.length, 0, "a day past is not asked for again");
  __S.todayDate = "2026-12-27"; showToday(0);
  asked[2].ok(day(2)); await settle();
  assert.deepEqual([__S.todayDate, hash, last()], ["", "#today", ["", 2, false]]);
  assert(Math.abs(timers.at(-1).ms - 301e3) < 2e3, "at the end of the Hub's day");
  timers.length = 0;
  refreshToday("s2"); refreshToday("s3"); refreshToday("s3");
  assert.equal(timers.length, 1);
  tdSoon = 1; fire(); assert.equal(asked.length, 4);
  asked[3].ok({ _notModified: true }); await settle();
  assert.deepEqual(last(), ["", 2, false]);
  loadToday(); asked[4].no(new Error("down")); await settle();
  assert.deepEqual([...last(), timers.at(-1).ms, tdSig], ["", 2, false, 30000, ""], "what is there stays through a Hub restart, and is asked for again");
  loadToday(); asked[5].ok(day(3, { ends_at: new Date(now - 5e3).toISOString() })); await settle();
  assert.equal(timers.at(-1).ms, 30000, "this computer's clock is ahead: no rush of requests");
  tdDays.get("").ends_at = new Date(now + 72e5).toISOString(); loadToday(); asked[6].ok({ _notModified: true }); await settle();
  assert.equal(timers.at(-1).ms, 600000, "a timer stands still while the computer sleeps");
  forgetDays(); showToday(0); asked[7].no(new Error("down")); await settle();
  assert.deepEqual(last(), ["", undefined, true]);
  timers.length = 0; refreshToday("s4"); assert.equal(timers.length, 1, "asked again once something moves");
  __S.todayOpen = false; fire(); loadToday();
  __S.todayOpen = __S.cachePreAuth = true; loadToday();
  assert.equal(asked.length, 8, "not once closed, nor before sign-in");
  process.stdout.write("ok");
})();
`)
}
