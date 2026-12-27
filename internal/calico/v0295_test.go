package calico

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestClipWorkerSummaryRunes(t *testing.T) {
	t.Parallel()
	if got := clipWorkerSummaryRunes("short", 10); got != "short" {
		t.Fatalf("short string changed: %q", got)
	}
	exact := strings.Repeat("中", 10)
	if got := clipWorkerSummaryRunes(exact, 10); got != exact {
		t.Fatalf("exact boundary string changed: %q", got)
	}
	over := strings.Repeat("测", 12) + "尾"
	got := clipWorkerSummaryRunes(over, 10)
	if !utf8.ValidString(got) {
		t.Fatalf("clipped string invalid UTF-8: %q", got)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("expected ellipsis suffix, got %q", got)
	}
	if utf8.RuneCountInString(got) != 11 {
		t.Fatalf("expected 11 runes (10 + ellipsis), got %d: %q", utf8.RuneCountInString(got), got)
	}
	if !strings.HasPrefix(got, strings.Repeat("测", 10)) {
		t.Fatalf("prefix mismatch: %q", got)
	}
	withTrailingSpace := "hello   \t\nworld"
	if g := clipWorkerSummaryRunes(withTrailingSpace, 8); g != "hello…" {
		t.Fatalf("expected trailing whitespace trimmed before ellipsis, got %q", g)
	}
}

func TestSuperStateSlimsEndedWorkersPreservesActiveAndShow(t *testing.T) {
	t.Parallel()
	sup, _, call := newPendingTestEnv(t)
	now := time.Now().UTC()

	longActiveTask := "任务目标（#t100）：" + strings.Repeat("活跃长任务描述", 200)
	longActiveReport := "阶段进展：" + strings.Repeat("活跃汇报详情", 120)
	longEndedTask := "任务目标（#t101）：" + strings.Repeat("已结束历史长提示词内容", 200)
	longEndedReport := "最终总结：" + strings.Repeat("已结束长最终报告细节", 120)
	recentEndedTask := "近期任务（#t102）：" + strings.Repeat("一小时内刚结束任务详情", 60)
	recentEndedReport := "近期汇报：" + strings.Repeat("一小时内刚结束汇报内容", 22)
	longGoneTask := "GoneTask:" + strings.Repeat("abcdefghij", 80)
	longGoneReport := "GoneReport:" + strings.Repeat("0123456789", 60)
	shortStoppedTask := "短任务说明"
	shortStoppedReport := "已完成"

	sup.mu.Lock()
	sup.st.Workers["wk-active"] = &Worker{
		Name:       "wk-active",
		Kind:       "codex",
		PaneID:     "w1:p1",
		Task:       longActiveTask,
		LastReport: longActiveReport,
		Status:     "working",
		CreatedAt:  now.Add(-5 * time.Minute),
		ReportAt:   now.Add(-1 * time.Minute),
	}
	sup.st.Workers["wk-ended"] = &Worker{
		Name:       "wk-ended",
		Kind:       "claude",
		Task:       longEndedTask,
		LastReport: longEndedReport,
		Status:     "done",
		Ended:      true,
		CreatedAt:  now.Add(-24 * time.Hour),
		EndedAt:    now.Add(-90 * time.Minute),
		ReportAt:   now.Add(-90 * time.Minute),
	}
	sup.st.Workers["wk-ended-recent"] = &Worker{
		Name:       "wk-ended-recent",
		Kind:       "claude",
		Task:       recentEndedTask,
		LastReport: recentEndedReport,
		Status:     "done",
		Ended:      true,
		CreatedAt:  now.Add(-30 * time.Minute),
		EndedAt:    now.Add(-15 * time.Minute),
		ReportAt:   now.Add(-15 * time.Minute),
	}
	sup.st.Workers["wk-expired-ended"] = &Worker{
		Name:      "wk-expired-ended",
		Kind:      "codex",
		Status:    "done",
		Ended:     true,
		CreatedAt: now.Add(-36 * time.Hour),
		EndedAt:   now.Add(-13 * time.Hour),
	}
	sup.st.Workers["wk-legacy-expired"] = &Worker{
		Name:      "wk-legacy-expired",
		Kind:      "codex",
		Status:    "done",
		Ended:     true,
		CreatedAt: now.Add(-13 * time.Hour),
	}
	sup.st.Workers["wk-gone"] = &Worker{
		Name:       "wk-gone",
		Kind:       "agy",
		Task:       longGoneTask,
		LastReport: longGoneReport,
		Status:     "gone",
		CreatedAt:  now.Add(-3 * time.Hour),
		ReportAt:   now.Add(-2 * time.Hour),
	}
	sup.st.Workers["wk-stopped"] = &Worker{
		Name:       "wk-stopped",
		Kind:       "codex",
		Task:       shortStoppedTask,
		LastReport: shortStoppedReport,
		Status:     "stopped",
		Ended:      true,
		CreatedAt:  now.Add(-30 * time.Minute),
		ReportAt:   now.Add(-20 * time.Minute),
	}
	sup.st.Timers = []*Timer{
		{ID: "m1", Spec: "daily 09:00", Text: "晨报", Enabled: true, NextRun: now.Add(time.Hour)},
		{ID: "m2", Spec: "in 30m", Text: "复核", Enabled: true, NextRun: now.Add(30 * time.Minute)},
		{ID: "m3", Spec: "daily 10:00", Text: "已停用", Enabled: false, NextRun: now.Add(2 * time.Hour)},
	}
	sup.mu.Unlock()

	// 1) GET /api/super slims ended/gone/stopped copies while keeping active untouched and reports timers_count
	rec := call(http.MethodGet, "/api/super", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/super status=%d body=%s", rec.Code, rec.Body.String())
	}
	var view superView
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatalf("unmarshal /api/super: %v", err)
	}
	if view.TimersCount != 2 {
		t.Fatalf("timers_count = %d, want 2 (only enabled timers)", view.TimersCount)
	}
	byName := map[string]*Worker{}
	for _, w := range view.Workers {
		byName[w.Name] = w
	}

	if got := byName["wk-active"]; got == nil || got.Task != longActiveTask || got.LastReport != longActiveReport || got.LastReportClipped {
		t.Fatalf("active worker must not be slimmed: got=%+v", got)
	}
	if got := byName["wk-ended"]; got == nil || !strings.HasSuffix(got.Task, "…") || utf8.RuneCountInString(got.Task) > endedWorkerOldTaskMaxRunes+1 {
		t.Fatalf("ended (>1h) worker task not slimmed to <=%d+1 runes: runes=%d got=%+v", endedWorkerOldTaskMaxRunes, utf8.RuneCountInString(got.Task), got)
	}
	if got := byName["wk-ended"]; !strings.HasSuffix(got.LastReport, "…") || utf8.RuneCountInString(got.LastReport) > endedWorkerLastReportMaxRunes+1 || !got.LastReportClipped {
		t.Fatalf("ended worker last_report not slimmed to <=%d+1 runes with clipped flag: runes=%d clipped=%v", endedWorkerLastReportMaxRunes, utf8.RuneCountInString(got.LastReport), got.LastReportClipped)
	}
	if got := byName["wk-ended"]; !strings.HasPrefix(got.Task, "任务目标（#t101）：") || !strings.HasPrefix(got.LastReport, "最终总结：") {
		t.Fatalf("ended worker prefix lost: task=%q report=%q", got.Task, got.LastReport)
	}
	if got := byName["wk-ended-recent"]; got == nil || !strings.HasSuffix(got.Task, "…") || utf8.RuneCountInString(got.Task) > endedWorkerTaskMaxRunes+1 || utf8.RuneCountInString(got.Task) <= endedWorkerOldTaskMaxRunes+1 {
		t.Fatalf("recent (<1h) ended worker task should keep 400-rune cap (not 120-rune old cap): runes=%d got=%+v", utf8.RuneCountInString(got.Task), got)
	}
	if got := byName["wk-ended-recent"]; !strings.HasSuffix(got.LastReport, "…") || utf8.RuneCountInString(got.LastReport) > endedWorkerLastReportMaxRunes+1 || !got.LastReportClipped {
		t.Fatalf("recent ended worker last_report (>160 runes) must slim to <=%d+1 with LastReportClipped=true: runes=%d clipped=%v", endedWorkerLastReportMaxRunes, utf8.RuneCountInString(got.LastReport), got.LastReportClipped)
	}
	if got := byName["wk-gone"]; got == nil || !strings.HasSuffix(got.Task, "…") || utf8.RuneCountInString(got.Task) > endedWorkerOldTaskMaxRunes+1 {
		t.Fatalf("gone (>1h) worker task not slimmed to <=%d+1 runes: got=%+v", endedWorkerOldTaskMaxRunes, got)
	}
	if got := byName["wk-gone"]; !strings.HasSuffix(got.LastReport, "…") || utf8.RuneCountInString(got.LastReport) > endedWorkerLastReportMaxRunes+1 || !got.LastReportClipped {
		t.Fatalf("gone worker last_report not slimmed to <=%d+1 runes with clipped flag: runes=%d clipped=%v", endedWorkerLastReportMaxRunes, utf8.RuneCountInString(got.LastReport), got.LastReportClipped)
	}
	if got := byName["wk-stopped"]; got == nil || got.Task != shortStoppedTask || got.LastReport != shortStoppedReport || got.LastReportClipped {
		t.Fatalf("short stopped worker must stay intact without ellipsis: got=%+v", got)
	}
	if byName["wk-expired-ended"] != nil {
		t.Fatalf("worker ended >12h ago must be omitted from /api/super: got=%+v", byName["wk-expired-ended"])
	}
	if byName["wk-legacy-expired"] != nil {
		t.Fatalf("legacy ended worker created >12h ago without EndedAt must be omitted from /api/super: got=%+v", byName["wk-legacy-expired"])
	}

	// 2) Underlying store remains 100% lossless (no in-place mutation)
	sup.mu.Lock()
	if sup.st.Workers["wk-ended"].Task != longEndedTask || sup.st.Workers["wk-ended"].LastReport != longEndedReport {
		sup.mu.Unlock()
		t.Fatalf("superState mutated underlying store worker fields")
	}
	sup.mu.Unlock()

	// 3) GET /api/super/show/{worker} and GET /api/super/worker/{name} stay 100% lossless
	showRec := call(http.MethodGet, "/api/super/show/wk-ended", nil)
	if showRec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/show/wk-ended status=%d body=%s", showRec.Code, showRec.Body.String())
	}
	if !strings.Contains(showRec.Body.String(), longEndedTask) || !strings.Contains(showRec.Body.String(), longEndedReport) {
		t.Fatalf("GET /api/super/show must remain 100%% lossless for task and last_report")
	}
	detailRec := call(http.MethodGet, "/api/super/worker/wk-ended", nil)
	if detailRec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/worker/wk-ended status=%d body=%s", detailRec.Code, detailRec.Body.String())
	}
	var detail struct {
		Worker *Worker `json:"worker"`
	}
	if err := json.Unmarshal(detailRec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("unmarshal /api/super/worker/wk-ended: %v", err)
	}
	if detail.Worker == nil || detail.Worker.Task != longEndedTask || detail.Worker.LastReport != longEndedReport || detail.Worker.LastReportClipped {
		t.Fatalf("GET /api/super/worker/wk-ended must remain 100%% lossless: got=%+v", detail.Worker)
	}
}

func TestWebV0295PerfDockMemoryAndAnchors(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert");

const htmlSrc = fs.readFileSync("web/index.html", "utf8");
const bundle = require("./scripts/web-bundle.cjs");
const cssSrc = bundle.readWebAppCSS();
const appSrc = bundle.readWebAppJS();
const panelsSrc = bundle.readWebAppPanelsJS();
const allAppSrc = bundle.readWebAllAppJS();

// ─── 1. Static Contracts ───
// 1a) P2-2 idle power-saving & residual scroll/recalc perf fixes
assert.ok(!/\.thread\s*>\s*\*\s*\+\s*\*\s*\{/.test(cssSrc), "universal adjacent-sibling .thread > * + * rule must be replaced by flex gap to prevent full-subtree recalc");
assert.ok(cssSrc.includes("--thread-gap: 28px") && cssSrc.includes("gap: var(--thread-gap)"), ".thread must use flex gap via --thread-gap");
assert.ok(cssSrc.includes(".viewer.chatbg") && !/\.viewer\.chatbg[^{]*\{[^}]*will-change:\s*scroll-position/m.test(cssSrc), "chat scroller must avoid permanent will-change: scroll-position");
// Desktop .msg-acts transition gate: pure opacity/visibility only, strictly scoped inside
// @media (hover: hover) and (prefers-reduced-motion: no-preference), zero resting will-change/translate3d,
// and frozen by .viewer.chatbg.is-scrolling { transition: none !important; }.
{
  const stripCss = cssSrc.replace(/\/\*[\s\S]*?\*\//g, "");
  const rules = [];
  (function walk(str, media) {
    let i = 0;
    while (i < str.length) {
      while (i < str.length && /\s/.test(str[i])) i++;
      if (i >= str.length) break;
      const brace = str.indexOf("{", i);
      const semi = str.indexOf(";", i);
      if (str[i] === "@" && semi >= 0 && (brace < 0 || semi < brace)) { i = semi + 1; continue; }
      if (brace < 0) break;
      const head = str.slice(i, brace).trim().replace(/\s+/g, " ");
      let depth = 1, j = brace + 1;
      while (j < str.length && depth > 0) { if (str[j] === "{") depth++; else if (str[j] === "}") depth--; j++; }
      const inner = str.slice(brace + 1, j - 1);
      if (head.startsWith("@media ")) walk(inner, media ? media + " & " + head : head);
      else if (head.startsWith("@supports ")) walk(inner, media);
      else if (!head.startsWith("@")) rules.push({ media, sel: head, body: inner.trim().replace(/\s+/g, " ") });
      i = j;
    }
  })(stripCss, "");
  const splitTop = (val) => {
    const out = []; let cur = "", p = 0;
    for (const ch of val) { if (ch === "(") p++; else if (ch === ")") p--; if (ch === "," && p === 0) { out.push(cur.trim()); cur = ""; } else cur += ch; }
    if (cur.trim()) out.push(cur.trim());
    return out;
  };
  let desktopFadeRules = 0;
  for (const r of rules) {
    const isMsgActsBar = r.sel.split(",").some((s) => /\.msg-acts(?::[a-z-]+(?:\([^)]*\))?)*\s*$/.test(s.trim()));
    if (!isMsgActsBar || !/\btransition\s*:/.test(r.body)) continue;
    if (r.sel.includes(".is-scrolling")) continue;
    if (r.media.includes("hover: none")) continue;
    assert.ok(
      r.media.includes("hover: hover") && r.media.includes("prefers-reduced-motion: no-preference"),
      "desktop .msg-acts transition must only live inside @media (hover: hover) and (prefers-reduced-motion: no-preference): " + r.media + " :: " + r.sel,
    );
    assert.ok(!/\bwill-change\s*:|translate3d\s*\(/i.test(r.body), "desktop .msg-acts transition rule must not introduce will-change or translate3d: " + r.body);
    const props = splitTop(r.body.match(/\btransition\s*:\s*([^;]+)/)[1]).map((part) => part.split(/\s+/)[0]);
    assert.ok(props.length > 0 && props.every((p) => p === "opacity" || p === "visibility"), "desktop .msg-acts transition must allow only pure opacity/visibility, got " + props.join(", "));
    desktopFadeRules++;
  }
  assert.ok(desktopFadeRules >= 2, "expected desktop resting + hover/focus .msg-acts fade rules");
  assert.ok(
    cssSrc.includes("#v-calico .viewer.chatbg.is-scrolling :is(.msg-acts, .msg-acts > *, .re, .re-tail) { transition: none !important; }"),
    ".viewer.chatbg.is-scrolling must freeze .msg-acts transitions with transition: none !important",
  );
}
assert.ok(!cssSrc.includes(".crew.is-overflow") && cssSrc.includes(".td-workers.is-overflow"), "ScrollTimeline strip-fade mask must remain gated behind .td-workers.is-overflow (deprecated .crew removed)");
assert.ok(cssSrc.includes("html.is-bg .dot::after") && cssSrc.includes("html.is-idle .dot::after"), "idle/background animation power-saving gates must exist");
assert.ok(!cssSrc.includes("is-scroll-paused") && !appSrc.includes("is-scroll-paused"), "main-chat scroll must NOT freeze sidebar/crew working spinners (#t13213)");
assert.ok(!/\.dot\.idle\s*\{[^}]*animation:/.test(cssSrc), ".dot.idle must be calm static with zero infinite animation");
assert.ok(cssSrc.includes("wait-halo 2.8s ease-in-out infinite"), "preserve active wait-halo animation contract");

// 1b) Single plain-text 小本本 trigger + inline section-1 进行中/话题 slash toggle, desktop drawer main-stream calm & detached user media cards
assert.ok(!htmlSrc.includes('id="calico-threads-btn"') && !htmlSrc.includes('id="calico-threads-pop"') && !htmlSrc.includes('id="np-threads-body"') && htmlSrc.includes('id="np-panel-threads"') && htmlSrc.includes('id="np-tabs"'), "threads list lives inside section-1 #np-panel-threads of #notes-pane with inline #np-tabs and no duplicate top-bar button");
assert.ok(!htmlSrc.includes('id="dk-tablist"') && !htmlSrc.includes('id="dk-tab-notes"') && !htmlSrc.includes('id="dk-tab-threads"'), "legacy #dk-tablist markup stays removed");
assert.ok(!htmlSrc.includes("展开详情"), "notebook card must never include a bottom 展开详情 text bar");
assert.ok(htmlSrc.includes('id="np-threads-more"') && htmlSrc.includes('id="np-files-more"') && htmlSrc.includes('id="np-timers-more"'), "notebook must restore +N overflow pills");
const notesBtnHtml = htmlSrc.match(/<button[^>]*id="open-notes-btn"[\s\S]*?<\/button>/)?.[0] || "";
const thTabHtml = htmlSrc.match(/<button[^>]*id="np-tab-threads"[\s\S]*?<\/button>/)?.[0] || "";
assert.ok(notesBtnHtml.includes("小本本") && !notesBtnHtml.includes("<svg") && notesBtnHtml.includes('id="open-notes-dot"'), "notebook trigger must be plain-text 小本本 button with subtle pending dot and no SVG icon");
assert.ok(thTabHtml.includes("话题") && !thTabHtml.includes("<svg") && thTabHtml.includes('id="calico-threads-dot"'), "in-card 话题 tab must expose subtle pending dot without trailing number badge");
assert.ok(!htmlSrc.includes('id="td-back"'), "thread focus drawer header must omit redundant ← 话题线 back button");
assert.ok(cssSrc.includes(".calico-top::after") && cssSrc.includes("height: 10px;") && !cssSrc.includes(".calico-top.is-scrolled"), ".calico-top must use subtle 10px bottom fade without bottom hairline");
assert.ok(!appSrc.includes("+ 添加好友边牧"), "integrations top status row must not render redundant + 添加好友边牧 CTA button");
assert.ok(cssSrc.includes("--notes-reserve: calc(var(--notes-w) + var(--notes-gap))"), "wide desktop must preserve v0.2.94 left-biased --notes-reserve layout");
assert.ok(cssSrc.includes(".notepane.is-hidden") && cssSrc.includes("transform-origin: right top") && cssSrc.includes("translate3d(10px, 0, 0) scale(.988)"), "desktop notebook open/close must use silky compositor transform+opacity");
assert.ok(cssSrc.includes("transform: translate3d(var(--notes-shift), 0, 0)"), "main chat yield for notebook must use pure GPU transform translate3d without column-width rewrap");
assert.ok(cssSrc.includes(".np-fold") && cssSrc.includes("grid-template-rows: 0fr") && cssSrc.includes("grid-template-rows: 1fr"), "notebook compact<->expand must use isolated 0fr->1fr grid-row disclosure");
assert.ok(cssSrc.includes("#v-calico.is-parked") && cssSrc.includes("contain: strict"), "#v-calico must use parked layer with strict containment instead of display:none churn");
assert.ok(cssSrc.includes(".app.has-thread #v-calico .viewer") && cssSrc.includes(".is-main-focused"), "desktop side-by-side thread drawer must gently dim left main stream and restore on hover/focus/click");
assert.ok(cssSrc.includes(".mine-media") && cssSrc.includes(".msg.user.is-media-only"), "user image messages must render detached rounded media cards above compact text bubble or standalone without dark box");
assert.ok(appSrc.includes("async function smartScrollCalico") && appSrc.includes("function syncSideActive") && appSrc.includes("function setCalicoParked"), "smartScrollCalico, O(1) syncSideActive, and parked #v-calico must exist");

// ─── 2. Runtime VM Tests ───
function makeClassList() {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}
function makeEl(id = "") {
  const listeners = new Map();
  const attrs = new Map();
  const styles = new Map();
  const el = {
    id, tagName: "DIV", value: "", textContent: "", innerHTML: "",
    hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
    className: "", title: "",
    style: {
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
    scrollTop: 0, scrollHeight: 1200, clientHeight: 600, scrollWidth: 400, clientWidth: 400,
    offsetWidth: 400, offsetHeight: 98, offsetParent: {}, isConnected: true,
    _qs: {}, _qsa: {},
    addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    dispatch(type, ev = {}) {
      const e = { type, target: el, currentTarget: el, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [el], ...ev };
      for (const fn of [...(listeners.get(type) || [])]) fn(e);
      return e;
    },
    querySelector(sel) { if (el._qs[sel]) return el._qs[sel]; const c = makeEl(id + ":" + sel); el._qs[sel] = c; return c; },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.get(k) ?? ""; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    toggleAttribute(k, force) { const on = force === undefined ? !attrs.has(k) : !!force; if (on) attrs.set(k, ""); else attrs.delete(k); return on; },
    closest() { return null; }, contains() { return false; },
    append() {}, remove() {}, after() {}, focus() {}, click() {}, scrollIntoView() {},
    showModal() { el.open = true; }, close() { el.open = false; },
    getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}
const bySel = new Map();
function getEl(sel) {
  if (!bySel.has(sel)) {
    const el = makeEl(sel);
    el.parentElement = makeEl(sel + ":parent");
    bySel.set(sel, el);
  }
  return bySel.get(sel);
}
for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
  const f = getEl(formSel);
  f._qs["textarea"] = getEl(inputSel);
  f._qs[".send"] = formSel === "#td-composer" ? getEl("#td-send") : makeEl(formSel + " .send");
  f._qs[".files"] = makeEl(formSel + " .files");
  f._qs[".attach"] = makeEl(formSel + " .attach");
  f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
}
getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
getEl("#super-search").hidden = true;
getEl("#calico-menu").hidden = true;
getEl("#calico-threads-pop").hidden = true;
getEl("#file-view").hidden = true;

const docListeners = new Map();
const storage = new Map();
const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  hidden: false,
  hasFocus: () => true,
  createElement: (tag) => makeEl(tag),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
  querySelectorAll: () => [],
  addEventListener(type, fn) { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
  removeEventListener() {},
  dispatch(type, ev = {}) {
    const e = { type, target: makeEl("doc-target"), defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [], ...ev };
    for (const fn of [...(docListeners.get(type) || [])]) fn(e);
    return e;
  },
};
const rafQueue = [];
let perfNow = 0;
const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { rafQueue.push(fn); return rafQueue.length; },
  cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "MacIntel", clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1440, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, atob, AbortController,
  crypto: { randomUUID: () => "v0295-uuid" },
  performance: { now: () => perfNow },
  Event: class Event { constructor(t) { this.type = t; } },
  CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
  ResizeObserver: class { observe() {} disconnect() {} },
  MutationObserver: class { observe() {} disconnect() {} },
  IntersectionObserver: class { observe() {} disconnect() {} },
  EventSource: class { addEventListener() {} close() {} },
  Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
  localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  getComputedStyle: () => ({ getPropertyValue: () => "" }),
  getSelection: () => ({ isCollapsed: true, toString: () => "" }),
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true }) }),
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  globalThis.__test = { setView: (v) => { view = v; }, setBooted: (b) => { booted = !!b; }, route, setSup: (s) => { sup = normSup(s); }, setState: (s) => { state = s; }, syncAnimPowerState, superThreadWorkerFingerprint, setNotesExpanded, getNotesExpanded: () => notesExpanded, syncNotebookVisibility, setNotebookData: (d) => { notebookData = d; }, renderCalicoThreadsMenu, formatAutoNavSub, integrationsHTML, openThreadDrawer, getActiveThreadRoot: () => activeThreadRoot, replyOptsMarkup, showFilePane, closeFilePane, cancelCalicoLayoutLock, getCalicoLayoutLock: () => calicoLayoutLock, smartScrollCalico, renderPrefs, renderSuper, setCalicoStickBottom: (v) => { calicoStickBottom = !!v; }, getCalicoStickBottom: () => calicoStickBottom, mountAppPanelsIfRegistered };\n})();"
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
vm.runInNewContext(panelsSrc.replace("  return __panelsExport;\n};", "  Object.assign(globalThis.__test, { bucketDoneMemoryItems, renderMemoryHTML });\n  return __panelsExport;\n};"), ctx, { filename: "web/app-panels.js" });
ctx.__test.mountAppPanelsIfRegistered();
const T = ctx.__test;

// 2a) P2-2 power-saving states & superThreadWorkerFingerprint decoupling
T.setState({ ok: true, agents: [], shells: [] });
T.setSup({ router: { status: "idle", alive: true }, entries: [], workers: [{ name: "w1", status: "done", ended: true }] });
doc.hidden = false;
T.syncAnimPowerState();
assert.equal(doc.documentElement.classList.contains("is-idle"), true, "all-idle state must set html.is-idle");
assert.equal(doc.documentElement.classList.contains("is-bg"), false);

T.setSup({ router: { status: "idle", alive: true }, entries: [], workers: [{ name: "w1", status: "working", report_at: "t1", topic: "A" }] });
T.syncAnimPowerState();
assert.equal(doc.documentElement.classList.contains("is-idle"), false, "active working worker must clear html.is-idle");

const fp1 = T.superThreadWorkerFingerprint();
T.setSup({ router: { status: "idle", alive: true }, entries: [], workers: [{ name: "w1", status: "working", report_at: "t2", topic: "B" }] });
const fp2 = T.superThreadWorkerFingerprint();
assert.equal(fp1, fp2, "superThreadWorkerFingerprint must ignore report_at/topic churn");
T.setSup({ router: { status: "idle", alive: true }, entries: [], workers: [{ name: "w1", status: "done", ended: true }] });
const fp3 = T.superThreadWorkerFingerprint();
assert.notEqual(fp2, fp3, "superThreadWorkerFingerprint must invalidate on worker status/ended transition");
{ // what a stopped worker waits for shows in the chat's dispatch rows
  const w = { name: "w1", status: "blocked" }, a = { name: "w1", pane_id: "p1", status: "blocked", is_agent: true };
  const fpOf = (worker, agent) => {
    T.setSup({ router: { status: "idle", alive: true }, entries: [], workers: [worker] });
    T.setState({ ok: true, agents: [agent], shells: [] });
    return T.superThreadWorkerFingerprint();
  };
  const same = fpOf(w, a);
  assert.notEqual(fpOf({ ...w, blocked_kind: "router" }, a), same);
  assert.notEqual(fpOf(w, { ...a, blocked_kind: "quota" }), same);
  assert.notEqual(fpOf({ ...w, status: "error", error_kind: "quota" }, a), fpOf({ ...w, status: "error" }, a));
  T.setState({ ok: true, agents: [], shells: [] });
  T.setSup({ router: { status: "idle", alive: true }, entries: [], workers: [{ name: "w1", status: "done", ended: true }] });
}

doc.hidden = true;
T.syncAnimPowerState();
assert.equal(doc.documentElement.classList.contains("is-bg"), true, "document.hidden must set html.is-bg");
doc.hidden = false;
T.syncAnimPowerState();

// 2b) Independent top-bar 话题线 popover & 小本本 compact<->expand + Escape collapse + mutual exclusion
T.setView("calico");
const nowIso = new Date().toISOString();
T.setSup({
  router: { status: "idle", alive: true },
  entries: [{ id: "e1", role: "calico", text: "要发布吗？", at: nowIso, options: ["发版", "暂缓"] }],
  pending: [{ id: "e1", at: nowIso, summary: "要发布吗？", options: ["发版", "暂缓"] }],
  workers: [],
});
T.setNotebookData({
  date: "2026-11-27",
  tasks: [
    { id: "t1", title: "任务 1", note: "详情 1", tone: "live" },
    { id: "t2", title: "任务 2", note: "详情 2", tone: "attn" },
    { id: "t3", title: "任务 3", note: "详情 3", tone: "live" },
    { id: "t4", title: "任务 4", note: "详情 4", tone: "idle" },
  ],
  artifacts: [],
  timers: [],
});
ctx.innerWidth = 1440;
T.syncNotebookVisibility();
T.renderCalicoThreadsMenu();
assert.equal(getEl("#open-notes-dot").hidden, false, "top-bar 小本本 button shows subtle pending dot when pending > 0");
assert.equal(getEl("#calico-threads-dot").hidden, false, "in-card 话题 tab shows pending dot when pending > 0");
assert.equal(getEl("#notes-pane").classList.contains("is-hidden"), false);
assert.equal(getEl("#notes-pane").getAttribute("data-side-mode"), "threads");
assert.equal(T.getNotesExpanded(), false);

// Expand via blank click, collapse via Escape
getEl("#notes-pane").dispatch("click", { target: makeEl("blank") });
assert.equal(T.getNotesExpanded(), true, "blank click expands floating notebook");
assert.equal(getEl("#notes-pane").classList.contains("is-expanded"), true);
doc.dispatch("keydown", { key: "Escape" });
assert.equal(T.getNotesExpanded(), false, "Escape collapses expanded floating notebook back to compact");
assert.equal(getEl("#notes-pane").classList.contains("is-hidden"), false, "Escape from expanded stays open in compact state");

// Switch section 1 in-place to 书签 -> persists "pins" while keeping #np-body (files & timers) visible; click 小本本 -> closes & persists "none"; reopen -> restores tab; switch back -> persists "threads"
getEl("#np-tab-pins").dispatch("click");
assert.equal(getEl("#notes-pane").classList.contains("is-hidden"), false);
assert.equal(getEl("#notes-pane").getAttribute("data-side-mode"), "pins");
assert.equal(getEl("#np-panel-pins").hidden, false);
assert.equal(getEl("#np-panel-threads").hidden, true);
assert.equal(getEl("#np-body").hidden, false, "switching section 1 to 书签 must leave #np-body visible");
assert.equal(JSON.parse(storage.get("calico.sidePane")), "pins", "switching to pins persists calico.sidePane = pins");
getEl("#open-notes-btn").dispatch("click");
assert.equal(getEl("#notes-pane").classList.contains("is-hidden"), true);
assert.equal(getEl("#notes-pane").inert, true);
assert.equal(JSON.parse(storage.get("calico.sidePane")), "none", "closing side card persists calico.sidePane = none");
getEl("#open-notes-btn").dispatch("click");
assert.equal(getEl("#notes-pane").classList.contains("is-hidden"), false);
assert.equal(getEl("#notes-pane").getAttribute("data-side-mode"), "pins", "reopening restores last active tab");
getEl("#np-tab-threads").dispatch("click");
assert.equal(getEl("#notes-pane").getAttribute("data-side-mode"), "threads");
assert.equal(getEl("#np-panel-threads").hidden, false);
assert.equal(getEl("#np-panel-pins").hidden, true);
assert.equal(JSON.parse(storage.get("calico.sidePane")), "threads", "switching back to 话题 persists calico.sidePane = threads");

// Close & reopen notebook via card close × button
getEl("#np-close").dispatch("click");
assert.equal(getEl("#notes-pane").classList.contains("is-hidden"), true);
assert.equal(getEl("#notes-pane").inert, true);
assert.equal(JSON.parse(storage.get("calico.sidePane")), "none");
getEl("#open-notes-btn").dispatch("click");
assert.equal(getEl("#notes-pane").classList.contains("is-hidden"), false);
assert.equal(getEl("#notes-pane").inert, false);

// 2c) Decision card free-text reply dedup (#t11377)
const decEntry = { id: "e50", role: "calico", text: "怎么处理？", at: "2026-11-27T10:00:00Z", options: ["方案 A", "方案 B"] };
const pickedHtml = T.replyOptsMarkup({ ...decEntry, pick: { state: "picked", text: "方案 A", at: "2026-11-27T10:01:00Z" } }, 0, [decEntry], new Set());
assert.ok(pickedHtml.includes("已选：") && pickedHtml.includes("方案 A") && !pickedHtml.includes("is-replied"), "pure option click keeps 已选：<opt>");

const customHtml = T.replyOptsMarkup({ ...decEntry, pick: { state: "custom", text: "不要展开详情模式，保持单态卡片", at: "2026-11-27T10:02:00Z" } }, 0, [decEntry], new Set());
assert.ok(customHtml.includes("is-replied") && customHtml.includes("已文字回复"), "free-text reply renders light 已文字回复 pill");
assert.ok(!customHtml.includes("不要展开详情模式"), "free-text reply must NOT duplicate user's typed text in decision card pill or body");
assert.ok(!customHtml.includes("rr-custom-note"), "free-text reply must omit duplicate .rr-custom-note block");

const dismissHtml = T.replyOptsMarkup({ ...decEntry, pick: { state: "dismissed", at: "2026-11-27T10:03:00Z" } }, 0, [decEntry], new Set());
assert.ok(dismissHtml.includes("is-dismissed") && dismissHtml.includes("已划掉"), "dismissed card keeps 已划掉 state");

// 2d) Memory tasks/done/ progressive time bucketing (#t11370)
const refNow = new Date(2026, 10, 27, 15, 0, 0); // 2026-11-27 (Fri)
const doneItems = [
  { name: "tasks/done/today-a.md", text: "# 今日任务 A", size: 50, mod: new Date(2026, 10, 27, 14, 0, 0).toISOString() },
  { name: "tasks/done/today-b.md", text: "# 今日任务 B", size: 50, mod: new Date(2026, 10, 27, 9, 0, 0).toISOString() },
  { name: "tasks/done/yest.md", text: "# 昨日任务", size: 50, mod: new Date(2026, 10, 26, 18, 0, 0).toISOString() },
  { name: "tasks/done/near4d.md", text: "# 四天前任务", size: 50, mod: new Date(2026, 10, 23, 10, 0, 0).toISOString() },
  { name: "tasks/done/early-month.md", text: "# 本月初任务", size: 50, mod: new Date(2026, 10, 5, 10, 0, 0).toISOString() },
  { name: "tasks/done/prev-month.md", text: "# 上月归档任务\n含独特关键词火星计划", size: 60, mod: new Date(2026, 9, 18, 10, 0, 0).toISOString() },
];
const buckets = T.bucketDoneMemoryItems(doneItems, refNow);
assert.equal(buckets.length, 5, "expected 5 progressive time buckets (today, yesterday, 11-23, month-week, prev-month)");
assert.equal(buckets[0].label, "今天");
assert.equal(buckets[0].kind, "day");
assert.equal(buckets[0].items.length, 2);
assert.equal(buckets[1].label, "昨天");
assert.equal(buckets[1].kind, "day");
assert.ok(buckets[2].label.startsWith("11-23 周"), "near-7d bucket must format as MM-DD 周X: " + buckets[2].label);
assert.equal(buckets[2].kind, "day");
assert.equal(buckets[3].label, "11 月第 1 周");
assert.equal(buckets[3].kind, "week");
assert.equal(buckets[4].label, "2026 年 10 月");
assert.equal(buckets[4].kind, "month");

// Default idle render: ONLY the most recent day bucket ("今天") is open; older buckets start collapsed
const liveNow = new Date();
const liveDayMs = 24 * 60 * 60 * 1000;
const liveDoneItems = [
  { name: "tasks/done/today-a.md", text: "# 今日任务 A", size: 50, mod: new Date(liveNow.getTime() - 1000).toISOString() },
  { name: "tasks/done/yest.md", text: "# 昨日任务", size: 50, mod: new Date(liveNow.getTime() - liveDayMs).toISOString() },
  { name: "tasks/done/prev-month.md", text: "# 上月归档任务\n含独特关键词火星计划", size: 60, mod: new Date(liveNow.getTime() - 40 * liveDayMs).toISOString() },
];
const memFixture = { dir: "~/.calico", up_front: 100, messages: 0, loaded: 100, budget: 10000, dreams: [], files: liveDoneItems };
const memIdle = T.renderMemoryHTML(memFixture, "");
assert.ok(memIdle.html.includes('class="mem-done-buckets"'), "done list renders progressive buckets");
const openBucketCount = (memIdle.html.match(/<details class="mem-done-bucket" open/g) || []).length;
assert.equal(openBucketCount, 1, "only the single most recent day bucket must default open");
assert.ok(memIdle.html.includes('<details class="mem-done-bucket" open data-mem-key="done:day:'), "opened bucket must be a day bucket");
const memSearch = T.renderMemoryHTML(memFixture, "火星计划");
assert.equal(memSearch.matchedFiles, 1);
assert.ok(memSearch.html.includes('<details class="mem-done" open'), "search hit auto-expands outer mem-done");
assert.ok(memSearch.html.includes('<details class="mem-done-bucket" open'), "search hit auto-expands matched month bucket");

// 2e) .filepane open/close scroll anchoring (#t11394)
const sc = getEl("#super-thread").parentElement;
sc.scrollTop = 420;
sc.scrollHeight = 1600;
sc.clientHeight = 600;
let msgTop = 120;
const msgRow = makeEl("anchor-msg");
msgRow.dataset.id = "e42";
msgRow.getBoundingClientRect = () => ({ top: msgTop, bottom: msgTop + 80, left: 0, right: 500, width: 500, height: 80 });
getEl("#super-thread")._qsa[".msg[data-id], .event[data-id]"] = [msgRow];
getEl("#super-thread")._qs['.msg[data-id="e42"], .event[data-id="e42"]'] = msgRow;
sc.getBoundingClientRect = () => ({ top: 100, bottom: 700, left: 0, right: 600, width: 600, height: 600 });

rafQueue.length = 0;
T.showFilePane();
assert.ok(getEl("#app").classList.contains("has-file"), "showFilePane must add .has-file");
const openLock = T.getCalicoLayoutLock();
assert.ok(openLock && openLock.snap && openLock.snap.anchorId === "e42", "showFilePane must arm calico layout scroll lock anchored to visible message e42");
// Simulate column narrow causing msgRow to drift +140px downward -> rAF lock compensates scrollTop by +140px
msgTop = 260;
perfNow = 50;
const frameBatch = rafQueue.splice(0);
for (const fn of frameBatch) fn(perfNow);
assert.equal(sc.scrollTop, 560, "layout lock must restore scrollTop to keep anchored message fixed in viewport");

T.closeFilePane();
assert.ok(!getEl("#app").classList.contains("has-file"), "closeFilePane must remove .has-file");
const closeLock = T.getCalicoLayoutLock();
assert.ok(closeLock && closeLock.snap && closeLock.snap.anchorId === "e42", "closeFilePane must preserve layout scroll lock so closing CSV/file preview does not drift main chat");
// Finish the layout lock before later scenarios replace the queued frames.
T.cancelCalicoLayoutLock();

// 2f) Sidebar 自动化 overview subtitle (quiet by default, hover tooltip preserved) & clean integrations top row
assert.deepEqual(
  T.formatAutoNavSub({ integrations_summary: { connected: 2, error: 0 }, timers_count: 3 }),
  { text: "", err: false, title: "自动化 · 已连通 2 项 · 3 个定时" },
);
assert.deepEqual(
  T.formatAutoNavSub({ integrations_summary: { connected: 2, error: 1 }, timers_count: 2 }),
  { text: "1 接入异常", err: true, title: "1 个外部接入异常，点开检查接入状态" },
);
assert.deepEqual(
  T.formatAutoNavSub({ integrations_summary: { connected: 0, error: 0 }, timers_count: 0 }),
  { text: "", err: false, title: "自动化 · 管理记忆、定时与接入" },
);
const intHtml = T.integrationsHTML({ integrations: [], notify: {}, hook_key: "k" });
assert.ok(!intHtml.includes("peer-int-card") && !intHtml.includes("data-peer-open"), "no retired integration card or actions");

(async () => {
  // 2g) #t11669 Distance-aware smartScrollCalico: near -> direct smooth; far -> auto teleport ~180px + short smooth glide
  const calls = [];
  const fakeSc = {
    scrollTop: 0,
    scrollHeight: 12000,
    clientHeight: 800,
    scrollTo({ top, behavior }) {
      calls.push({ top: Math.round(top), behavior });
      this.scrollTop = top;
    },
    addEventListener() {},
    removeEventListener() {},
  };
  // Near jump (600px <= 1200px): single smooth scroll
  calls.length = 0;
  const nearMode = await T.smartScrollCalico(fakeSc, 600);
  assert.equal(nearMode, "smooth", "near jump must use direct smooth scroll");
  assert.equal(calls.length, 1);
  assert.equal(calls[0].behavior, "smooth");
  assert.equal(calls[0].top, 600);

  // Far jump downward (600 -> 9000, delta=8400 > 1200): instant auto teleport to 8820, rAF, then 180px smooth glide to 9000
  calls.length = 0;
  rafQueue.length = 0;
  const farPromise = T.smartScrollCalico(fakeSc, 9000);
  assert.equal(calls.length, 1, "far jump must synchronously teleport first before rAF");
  assert.equal(calls[0].behavior, "auto", "far jump teleport must use behavior:auto");
  assert.equal(calls[0].top, 8820, "far jump must teleport to 180px before target (9000-180)");
  while (rafQueue.length) rafQueue.shift()(16);
  const farMode = await farPromise;
  assert.equal(farMode, "teleport-glide", "far jump must complete with teleport-glide");
  assert.equal(calls.length, 2);
  assert.equal(calls[1].behavior, "smooth", "second phase must be short smooth glide");
  assert.equal(calls[1].top, 9000);

  // Far jump upward (9000 -> 400): instant auto teleport to 580, rAF, then smooth glide to 400
  calls.length = 0;
  rafQueue.length = 0;
  const upPromise = T.smartScrollCalico(fakeSc, 400);
  assert.equal(calls[0].behavior, "auto");
  assert.equal(calls[0].top, 580, "upward far jump must teleport to 180px below target (400+180)");
  while (rafQueue.length) rafQueue.shift()(32);
  await upPromise;
  assert.equal(calls[1].behavior, "smooth");
  assert.equal(calls[1].top, 400);

  // 2h) #t11654 / #t11679: Parked #v-calico preserves layout tree across route switches & renderPrefs caches unchanged HTML
  T.setBooted(true);
  T.setView("");
  ctx.location.hash = "#/calico";
  T.route();
  assert.equal(getEl("#v-calico").hidden, false);
  assert.equal(getEl("#v-calico").classList.contains("is-parked"), false);
  const prefsEl = getEl("#prefs-body");
  let prefsHtmlWrites = 0;
  let prefsHtmlVal = prefsEl.innerHTML;
  Object.defineProperty(prefsEl, "innerHTML", {
    get: () => prefsHtmlVal,
    set: (v) => { prefsHtmlWrites++; prefsHtmlVal = v; },
    configurable: true,
  });
  ctx.location.hash = "#/prefs";
  T.route();
  assert.equal(getEl("#v-calico").hidden, false, "leaving #/calico must keep #v-calico mounted (not display:none)");
  assert.equal(getEl("#v-calico").classList.contains("is-parked"), true, "leaving #/calico must apply .is-parked");
  assert.equal(getEl("#v-calico").getAttribute("aria-hidden"), "true", "parked #v-calico must set aria-hidden");
  assert.equal(prefsHtmlWrites, 1, "first visit to #/prefs writes HTML once");
  ctx.location.hash = "#/calico";
  T.route();
  assert.equal(getEl("#v-calico").classList.contains("is-parked"), false, "returning to #/calico unparks instantly");
  assert.equal(getEl("#v-calico").hasAttribute("aria-hidden"), false, "unparked #v-calico restores a11y visibility");
  ctx.location.hash = "#/prefs";
  T.route();
  assert.equal(prefsHtmlWrites, 1, "second visit to #/prefs with unchanged state must skip innerHTML rebuild");

  // 2i) #t11640: Sticky-bottom snaps when attachment <img> finishes loading, and yields when user wheels upward
  ctx.location.hash = "#/calico";
  T.route();
  const threadBox = getEl("#super-thread");
  const chatSc = threadBox.parentElement;
  chatSc.scrollHeight = 1400;
  chatSc.clientHeight = 600;
  let scrollTop = 800;
  Object.defineProperty(chatSc, "scrollTop", {
    get: () => scrollTop,
    set(top) { scrollTop = Math.max(0, Math.min(chatSc.scrollHeight - chatSc.clientHeight, top)); },
  });
  T.setCalicoStickBottom(true);
  chatSc.scrollHeight = 1950; // simulate async image expanding bubble height
  threadBox.dispatch("load", { target: { tagName: "IMG" } });
  assert.ok(Math.abs(chatSc.scrollHeight - chatSc.clientHeight - chatSc.scrollTop) <= 2,
    "image load while sticky-bottom keeps the viewport within 2px of the tail");
  chatSc.dispatch("wheel", { deltaY: -40 });
  assert.equal(T.getCalicoStickBottom(), false, "upward wheel must immediately cancel sticky-bottom");
  chatSc.scrollTop = 1200;
  chatSc.scrollHeight = 2300;
  threadBox.dispatch("load", { target: { tagName: "IMG" } });
  assert.equal(chatSc.scrollTop, 1200, "image load after upward wheel must not yank user back to bottom");

  console.log("OK: all v0.2.95+v0.3.1 perf, notebook/threads split, memory-bucket, reply-dedup, filepane-anchor, auto-sub, smart-scroll, parked-view & image-stick checks passed");
})().catch((e) => { console.error(e); process.exit(1); });
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("v0.2.95 UI checks failed: %v\n%s", err, string(out))
	}
}
