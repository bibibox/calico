package calico

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bibibox/calico/internal/gitforge"
)

// TestDelegateDecisionBackendApprovalSafety verifies two backend guarantees for
// the quick "delegate decision" chip (「就决定交给你了」/「Your call」):
//
//  1. Binding an external approval scope via --approval-action / SetApprovalScope
//     stamps Entry.ApprovalAction (persisted in SQLite and returned in /api/super)
//     so the Web UI can deterministically hide the chip on external-approval cards
//     even when option labels look generic.
//  2. Picking a delegation phrase via POST /api/super/say {pick: true} settles
//     the card with Pick.State="picked" and clears pending, while NEVER activating
//     the card's external-send approval token.
func TestDelegateDecisionBackendApprovalSafety(t *testing.T) {
	t.Parallel()
	hubA := newTestAPIHub(t, "hub-a")

	// 1) Explicit approval_action stamps Entry.ApprovalAction and surfaces in /api/super.
	_, scopedRaw := hubA.doOwner("POST", "/api/super/reply", map[string]any{
		"text":             "请确认这条外发评论草稿",
		"options":          []string{"方案 A", "方案 B"},
		"approval_action":  "forge_comment",
		"approval_target":  "mockforge:org/repo#12",
		"approval_options": []string{"1"},
	})
	var scopedOut struct {
		Entry string `json:"entry"`
	}
	if err := json.Unmarshal(scopedRaw, &scopedOut); err != nil || scopedOut.Entry == "" {
		t.Fatalf("decode scoped reply: err=%v raw=%s", err, scopedRaw)
	}

	// Target/options-only scope (empty approval_action) is rejected fail-closed (HTTP 400).
	rExt, extRaw := hubA.doOwner("POST", "/api/super/reply", map[string]any{
		"text":            "草稿待确认",
		"options":         []string{"好", "再改改"},
		"approval_target": "oc_target_1",
	})
	if rExt.StatusCode != 400 {
		t.Fatalf("target-only scope status=%d, want 400 raw=%s", rExt.StatusCode, extRaw)
	}

	// Wildcard approval_action="external" is rejected fail-closed (HTTP 400).
	rExtAction, extActionRaw := hubA.doOwner("POST", "/api/super/reply", map[string]any{
		"text":            "通用外发草稿待确认",
		"options":         []string{"发出去", "取消"},
		"approval_action": "external",
	})
	if rExtAction.StatusCode != 400 {
		t.Fatalf("wildcard external-action reply status=%d, want 400 raw=%s", rExtAction.StatusCode, extActionRaw)
	}

	// Pure peer: FYI --opt card (no approval_action) inherits peer: Ref while leaving ApprovalAction empty.
	hubA.sup.mu.Lock()
	peerFyiEv := hubA.sup.addEntryLocked("event", mainThread, "Sam 的 Calico 发来知会：字段迁移", "peer:sam:schema-sync", "info")
	hubA.sup.mu.Unlock()
	_, peerFyiRaw := hubA.doOwner("POST", "/api/super/reply", map[string]any{
		"text":    "收到 Sam 的字段迁移知会，是否写入项目笔记？",
		"re":      peerFyiEv.ID,
		"options": []string{"记进笔记", "忽略"},
	})
	var peerFyiOut struct {
		Entry string `json:"entry"`
	}
	if err := json.Unmarshal(peerFyiRaw, &peerFyiOut); err != nil || peerFyiOut.Entry == "" {
		t.Fatalf("decode peer fyi reply: err=%v raw=%s", err, peerFyiRaw)
	}

	// Ordinary --opt card leaves ApprovalAction empty.
	_, normalRaw := hubA.doOwner("POST", "/api/super/reply", map[string]any{
		"text":    "布局样式选哪一种？",
		"options": []string{"紧凑列表", "双栏网格"},
	})
	var normalOut struct {
		Entry string `json:"entry"`
	}
	if err := json.Unmarshal(normalRaw, &normalOut); err != nil || normalOut.Entry == "" {
		t.Fatalf("decode normal reply: err=%v raw=%s", err, normalRaw)
	}

	// Verify /api/super JSON exposes approval_action on scoped cards only.
	rSup, rawSup := hubA.doOwner("GET", "/api/super", nil)
	if rSup.StatusCode != 200 {
		t.Fatalf("GET /api/super status=%d body=%s", rSup.StatusCode, rawSup)
	}
	var snap struct {
		Entries []Entry       `json:"entries"`
		Pending []PendingItem `json:"pending"`
	}
	if err := json.Unmarshal(rawSup, &snap); err != nil {
		t.Fatalf("decode /api/super: %v", err)
	}
	byID := map[string]Entry{}
	for _, e := range snap.Entries {
		byID[e.ID] = e
	}
	if got := byID[scopedOut.Entry].ApprovalAction; got != "forge_comment" {
		t.Fatalf("scoped entry ApprovalAction = %q, want %q", got, "forge_comment")
	}
	if peerEnt := byID[peerFyiOut.Entry]; !strings.HasPrefix(peerEnt.Ref, "peer:") || peerEnt.ApprovalAction != "" {
		t.Fatalf("pure peer FYI entry = {Ref:%q ApprovalAction:%q}, want peer:* ref and empty ApprovalAction", peerEnt.Ref, peerEnt.ApprovalAction)
	}
	if got := byID[normalOut.Entry].ApprovalAction; got != "" {
		t.Fatalf("normal entry ApprovalAction = %q, want empty", got)
	}

	// Verify SQLite persistence survives reload.
	if hubA.sup.db != nil {
		reloaded := loadEntryByID(hubA.sup.db, scopedOut.Entry)
		if reloaded == nil || reloaded.ApprovalAction != "forge_comment" {
			t.Fatalf("SQLite reloaded scoped entry = %+v, want ApprovalAction=forge_comment", reloaded)
		}
	}

	// 2) Clicking「就决定交给你了」or「Your call」settles the card cleanly, clears pending,
	//    and NEVER activates an external-write approval token.
	for _, tc := range []struct {
		name string
		pick string
	}{
		{name: "zh", pick: "就决定交给你了"},
		{name: "en", pick: "Your call"},
	} {
		_, repRaw := hubA.doOwner("POST", "/api/super/reply", map[string]any{
			"text":    "配色方案二选一：" + tc.name,
			"options": []string{"暖白", "深灰"},
		})
		var repOut struct {
			Entry string `json:"entry"`
		}
		if err := json.Unmarshal(repRaw, &repOut); err != nil || repOut.Entry == "" {
			t.Fatalf("%s reply decode: %v %s", tc.name, err, repRaw)
		}
		rSay, rawSay := hubA.doOwner("POST", "/api/super/say", map[string]any{
			"text": tc.pick,
			"re":   repOut.Entry,
			"pick": true,
		})
		if rSay.StatusCode != 200 {
			t.Fatalf("%s pick status=%d body=%s", tc.name, rSay.StatusCode, rawSay)
		}
		var sayResp struct {
			Entry   string `json:"entry"`
			Trigger string `json:"trigger"`
			Picked  bool   `json:"picked"`
		}
		if err := json.Unmarshal(rawSay, &sayResp); err != nil || !sayResp.Picked || sayResp.Trigger == "" {
			t.Fatalf("%s unexpected pick response: %s", tc.name, rawSay)
		}

		// Entry settled with Pick.State="picked" and Pick.Text=tc.pick, removed from pending.
		hubA.sup.mu.Lock()
		ent := hubA.sup.findEntryLocked(repOut.Entry)
		trig := hubA.sup.findTriggerLocked(sayResp.Trigger)
		pend := hubA.sup.pendingLocked(hubA.sup.now())
		hubA.sup.mu.Unlock()
		if ent == nil || ent.Pick == nil || ent.Pick.State != "picked" || ent.Pick.Text != tc.pick {
			t.Fatalf("%s entry pick = %+v, want state=picked text=%q", tc.name, ent, tc.pick)
		}
		for _, p := range pend {
			if p.ID == repOut.Entry {
				t.Fatalf("%s entry %s must be removed from pending after delegate pick", tc.name, repOut.Entry)
			}
		}
		if trig == nil || trig.ApprovalToken != "" {
			t.Fatalf("%s delegate pick must NOT attach ApprovalToken to trigger: %+v", tc.name, trig)
		}
		if rec, ok := hubA.sup.approvalStatusForEntry(repOut.Entry); ok && rec.Status != approvalStatusRevoked {
			t.Fatalf("%s delegate pick must revoke pending approval token, got status=%q", tc.name, rec.Status)
		}
	}

	// 3) Delegate pick on a pure peer: FYI card (and on an approval-scoped card) also NEVER activates an approval token.
	for _, tc := range []struct {
		name    string
		entryID string
		pick    string
	}{
		{name: "peer-fyi-zh", entryID: peerFyiOut.Entry, pick: "就决定交给你了"},
		{name: "scoped-en", entryID: scopedOut.Entry, pick: "Your call"},
	} {
		rSay, rawSay := hubA.doOwner("POST", "/api/super/say", map[string]any{
			"text": tc.pick,
			"re":   tc.entryID,
			"pick": true,
		})
		if rSay.StatusCode != 200 {
			t.Fatalf("%s pick status=%d body=%s", tc.name, rSay.StatusCode, rawSay)
		}
		var sayResp struct {
			Trigger string `json:"trigger"`
			Picked  bool   `json:"picked"`
		}
		if err := json.Unmarshal(rawSay, &sayResp); err != nil || !sayResp.Picked || sayResp.Trigger == "" {
			t.Fatalf("%s unexpected pick response: %s", tc.name, rawSay)
		}
		hubA.sup.mu.Lock()
		trig := hubA.sup.findTriggerLocked(sayResp.Trigger)
		hubA.sup.mu.Unlock()
		if trig == nil || trig.ApprovalToken != "" {
			t.Fatalf("%s delegate pick must NOT attach ApprovalToken to trigger: %+v", tc.name, trig)
		}
		if rec, ok := hubA.sup.approvalStatusForEntry(tc.entryID); ok && rec.Status != approvalStatusRevoked {
			t.Fatalf("%s delegate pick must revoke pending approval token, got status=%q", tc.name, rec.Status)
		}
	}
}

// TestExternalApprovalPromptGuidanceContracts verifies that all
// external-channel guardrails (Feishu group feedback and
// GitForge advise/fallback) explicitly require --approval-action (plus target /
// --approve-opt guidance) so the Router binds SetApprovalScope and the Web UI
// deterministically hides「就决定交给你了」via hasExternalApprovalContext.
func TestExternalApprovalPromptGuidanceContracts(t *testing.T) {
	t.Parallel()

	// 1) Feishu group feedback guardrail requires --approve-opt on mixed cards (never "可选").
	fbTxt := formatFeishuGroupFeedbackWithBin("calico", "Alice (ou_1…9)", "oc_grp1", "om_msg9", "按钮遮挡", "")
	if !strings.Contains(fbTxt, "--approval-action feishu_reply --approval-target oc_grp1:om_msg9") ||
		!strings.Contains(fbTxt, "混合卡必填 `--approve-opt <发送选项标签或序号>`") ||
		!strings.Contains(fbTxt, "--approve-opt 1") ||
		strings.Contains(fbTxt, "可选 `--approve-opt") {
		t.Fatalf("feishu group feedback guardrail missing required mixed-card --approve-opt guidance:\n%s", fbTxt)
	}

	// 2) GitForge advise + agent-fallback guardrails require --approve-opt on mixed cards (never "可选").
	for _, mode := range []string{gitforge.ModeAdvise, gitforge.ModeAgent} {
		fsp, mgr, adapter, _ := newTestForgeEnv(t, &stubForgeProvider{name: "mockforge"})
		fsp.bin = "calico"
		sink := &managerSink{mgr: mgr, kind: "mockforge"}
		ok, err := adapter.Emit(context.Background(), gitforge.Config{HandleMode: mode}, gitforge.Item{
			Kind:   "comment",
			Repo:   "octo/calico",
			Number: 42,
			Title:  "Fix cache",
			Author: "reviewer",
			Body:   "Looks good",
			URL:    "https://example.com/octo/calico/pull/42",
			At:     time.Now(),
		}, sink)
		if err != nil || !ok {
			t.Fatalf("emitItem(%s): ok=%v err=%v", mode, ok, err)
		}
		fsp.mu.Lock()
		trigs := append([]*Trigger(nil), fsp.st.Triggers...)
		fsp.mu.Unlock()
		if len(trigs) != 1 {
			t.Fatalf("emitItem(%s) emitted %d triggers, want 1", mode, len(trigs))
		}
		want := "--approval-action forge_comment --approval-target mockforge:octo/calico#42"
		if !strings.Contains(trigs[0].Text, want) ||
			!strings.Contains(trigs[0].Text, "混合卡必填 `--approve-opt <发送选项标签或序号>`") ||
			!strings.Contains(trigs[0].Text, "--approve-opt 1") ||
			!strings.Contains(trigs[0].Text, "--confirm=<approval_token> - <<'EOF'") || // single-quoted: the shell leaves it alone
			strings.Contains(trigs[0].Text, "可选 `--approve-opt") {
			t.Fatalf("gitforge(%s) guardrail missing required mixed-card --approve-opt guidance:\n%s", mode, trigs[0].Text)
		}
	}

	// 5) End-to-end target alignment: CLI flags recommended in each guardrail bind
	//    SetApprovalScope and pass validateApprovalToken with the channel's exact target key.
	hub := newTestAPIHub(t, "hub-apv-e2e")
	for _, tc := range []struct {
		name        string
		action      string
		target      string
		approveOpts []string
	}{
		{name: "feishu_reply", action: approvalActionFeishuReply, target: "oc_grp1:om_msg9", approveOpts: []string{"1"}},
		{name: "forge_comment", action: approvalActionForgeComment, target: "mockforge:octo/calico#42", approveOpts: []string{"1"}},
	} {
		body, err := parseReply([]string{
			"草稿待确认",
			"--opt", "确认外发",
			"--opt", "先不发",
			"--approval-action", tc.action,
			"--approval-target", tc.target,
			"--approve-opt", tc.approveOpts[0],
		}, nil, true)
		if err != nil {
			t.Fatalf("%s parseReply: %v", tc.name, err)
		}
		rRep, rawRep := hub.doOwner("POST", "/api/super/reply", body)
		if rRep.StatusCode != 200 {
			t.Fatalf("%s reply status=%d body=%s", tc.name, rRep.StatusCode, rawRep)
		}
		var repOut struct {
			Entry string `json:"entry"`
		}
		if err := json.Unmarshal(rawRep, &repOut); err != nil || repOut.Entry == "" {
			t.Fatalf("%s decode reply: %v %s", tc.name, err, rawRep)
		}
		hub.sup.mu.Lock()
		ent := hub.sup.findEntryLocked(repOut.Entry)
		tok, ok := hub.sup.activateApprovalOnPickLocked(repOut.Entry, "确认外发", "t-pick-"+tc.name, hub.sup.now())
		hub.sup.mu.Unlock()
		if ent == nil || ent.ApprovalAction != tc.action {
			t.Fatalf("%s entry ApprovalAction = %+v, want %q", tc.name, ent, tc.action)
		}
		if !ok || tok == "" {
			t.Fatalf("%s activateApprovalOnPickLocked failed", tc.name)
		}
		if err := hub.sup.validateApprovalToken(tok, tc.action, tc.target); err != nil {
			t.Fatalf("%s validateApprovalToken(%q, %q) failed: %v", tc.name, tc.action, tc.target, err)
		}
		if err := hub.sup.validateApprovalToken(tok, tc.action, tc.target+"-other"); err == nil {
			t.Fatalf("%s validateApprovalToken must reject mismatched target", tc.name)
		}
	}
}

// TestDelegateDecisionChipJS validates the frontend single-constant copy,
// trigger & exemption rules, click-to-settle flow (main stream + thread drawer +
// bottom pending bar sync + SSE in-place receipt patch + rollback), and dual
// theme/touch CSS contracts in the web/ bundle.
func TestDelegateDecisionChipJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	script := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const root = process.cwd();
const bundle = require(path.resolve(root, "scripts/web-bundle.cjs"));
const webAppSrc = bundle.readWebAppJS(root);
const webCssSrc = bundle.readWebAppCSS(root);
const webI18nSrc = fs.readFileSync(path.resolve(root, "web/i18n.js"), "utf8");
const webCacheSrc = fs.readFileSync(path.resolve(root, "web/cache.js"), "utf8");

// ─── Static contracts: single copy constant, i18n parity, CSS dual-theme & touch rules ───
{
  const label = "web/i18n.js", i18n = webI18nSrc;
  assert.ok(i18n.includes('"calico.delegateDecision": "就决定交给你了"'), label + ": zh copy must be 就决定交给你了");
  assert.ok(i18n.includes('"calico.delegateDecision": "Your call"'), label + ": en copy must be Your call");
}
{
  const label = "web/app.js", app = webAppSrc;
  assert.ok(app.includes("const DELEGATE_DECISION_COPY = Object.freeze("), label + ": single copy constant exists");
  assert.ok(app.includes('zh: "就决定交给你了"') && app.includes('en: "Your call"'), label + ": constant holds zh/en copy");
  assert.ok(app.includes("function shouldShowDelegateDecisionBtn("), label + ": eligibility helper exists");
  assert.ok(!app.includes("DELEGATE_HIGH_RISK_PROSE_RE") && !app.includes("DELEGATE_HIGH_RISK_OPT_RE") && !app.includes("isHighRiskDecisionCard"), label + ": keyword high-risk hiding guardrail removed");
  assert.ok(app.includes('const PAW_SVG_INNER = \x60<g transform="rotate(-16 12 12)">'), label + ": shared PAW_SVG_INNER applies unified -16deg playful tilt across all UI paws");
  assert.ok(app.includes("const ICON_DELEGATE_PAW =") && app.includes('class="reply-delegate-paw"'), label + ": delegate paw icon constant exists");
  assert.ok(app.includes('class="reply-opt reply-opt-delegate"'), label + ": delegate chip uses .reply-opt.reply-opt-delegate");
}
{
  const label = "web/app.css", css = webCssSrc;
  assert.ok(css.includes(".reply-opt.reply-opt-delegate {"), label + ": base delegate chip style exists");
  assert.ok(css.includes("border-color: transparent;") && css.includes("background: transparent;"), label + ": muted ghost borderless rest state");
  assert.ok(css.includes(".reply-opt.reply-opt-delegate .reply-delegate-paw") && !css.includes("transform: rotate(-16deg);"), label + ": delegate paw inherits SVG tilt without double rotation");
  assert.ok(css.includes(".reply-opt.reply-opt-delegate:not(:disabled):hover .reply-delegate-paw") && css.includes("transform: rotate(3deg);"), label + ": tilted paw icon subtle +3deg hover straighten exists");
  assert.ok(css.includes(".reply-opt.reply-opt-delegate:not(:disabled):hover"), label + ": hover wash state exists");
  assert.ok(css.includes(".reply-opt.reply-opt-delegate { min-block-size: 44px;"), label + ": coarse pointer 44px target exists");
  assert.ok(css.includes(".reply-opt.reply-opt-delegate { border-radius: 18px; white-space: nowrap; }"), label + ": mobile nowrap rule exists");
  assert.ok(css.includes("@media (forced-colors: active)") && css.includes("border-color: ButtonBorder;"), label + ": forced-colors fallback exists");
}
{
  const label = "web/cache.js", cacheSrc = webCacheSrc;
  const cCtx = vm.createContext({ window: {}, localStorage: { getItem: () => null, setItem() {}, removeItem() {} }, console, Date, JSON, Math, Object, Array, String, Number, Boolean });
  cCtx.window = cCtx;
  vm.runInContext(cacheSrc, cCtx, { filename: label });
  const compact = cCtx.__calicoCache.compactPayload({
    entries: [{ id: "e_apv", role: "calico", text: "草稿", options: ["确认发送", "取消"], approval_action: "feishu_reply" }],
  }, {});
  assert.equal(compact.sup.entries[0].approval_action, "feishu_reply", label + ": compactEntry preserves approval_action");
}

// ─── Behavioral VM harness ───
function makeClassList(el) {
  const set = new Set();
  return {
    add(...c) { c.forEach((x) => { if (x) set.add(x); }); },
    remove(...c) { c.forEach((x) => set.delete(x)); },
    contains(x) { return set.has(x); },
    toggle(x, f) { if (f === undefined) { if (set.has(x)) { set.delete(x); return false; } set.add(x); return true; } if (f) set.add(x); else set.delete(x); return !!f; },
    get value() { return [...set].join(" "); },
    set value(v) { set.clear(); String(v || "").split(/\s+/).filter(Boolean).forEach((x) => set.add(x)); },
  };
}

function makeEl(id = "", tag = "DIV") {
  const attrs = new Map();
  const el = {
    id, tagName: tag, nodeType: 1,
    hidden: false, disabled: false, open: false,
    innerHTML: "", textContent: "", value: "",
    dataset: {}, style: { setProperty() {}, removeProperty() {} },
    classList: null,
    _listeners: new Map(),
    get className() { return this.classList.value; },
    set className(v) { this.classList.value = v; },
    addEventListener(t, fn) { if (!this._listeners.has(t)) this._listeners.set(t, []); this._listeners.get(t).push(fn); },
    removeEventListener() {},
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    append(...ns) { for (const n of ns) if (n && typeof n === "object") { n.parentNode = n.parentElement = el; el.children.push(n); } },
    appendChild(n) { el.append(n); return n; },
    prepend(...ns) { for (const n of ns) if (n && typeof n === "object") { n.parentNode = n.parentElement = el; el.children.unshift(n); } },
    insertBefore(n) { el.append(n); return n; },
    removeChild(n) { const i = el.children.indexOf(n); if (i >= 0) el.children.splice(i, 1); return n; },
    remove() {},
    replaceChildren(...ns) { el.children = []; el.append(...ns); },
    _qs: Object.create(null),
    querySelector(sel) {
      if (!sel || sel === "dialog[open]") return null;
      if (!el._qs[sel]) el._qs[sel] = makeEl();
      return el._qs[sel];
    },
    querySelectorAll() { return []; },
    closest() { return null; },
    matches() { return false; },
    contains(x) { return x === el; },
    focus() {}, blur() {}, scrollTo() {}, setSelectionRange() {},
    getBoundingClientRect() { return { top: 0, left: 0, right: 400, bottom: 40, width: 400, height: 40 }; },
    parentNode: null,
    parentElement: null,
    children: [],
  };
  el.classList = makeClassList(el);
  return el;
}

async function runSuite(label, appSrc, i18nSrc) {
  const els = new Map();
  const getEl = (sel) => {
    if (!els.has(sel)) {
      const id = sel.startsWith("#") ? sel.slice(1) : "";
      const e = makeEl(id);
      e.parentElement = makeEl("parent");
      els.set(sel, e);
    }
    return els.get(sel);
  };
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
    const f = getEl(formSel);
    f.querySelector = (s) => {
      if (s === "textarea") return getEl(inputSel);
      if (s === ".send" || s === ".files" || s === ".attach" || s === 'input[type="file"]') return getEl(formSel + " " + s);
      return null;
    };
  }
  const scroller = makeEl("super-scroller");
  scroller.clientHeight = 700;
  scroller.scrollHeight = 700;
  scroller.scrollTop = 0;
  getEl("#super-thread").parentElement = scroller;
  getEl("#td-list").parentElement = getEl("#td-body");
  getEl("#thread-drawer").hidden = true;
  getEl("#thread-scrim").hidden = true;
  getEl("#file-view").hidden = true;

  let fetchCalls = [];
  let failNextSay = false;
  const storage = new Map();
  const sandbox = {
    console,
    setTimeout: (fn, ms = 0) => (ms <= 500 ? setTimeout(fn, 1) : 1), clearTimeout, setInterval: () => 1, clearInterval() {},
    Promise, URL, URLSearchParams, Date, Math, JSON, Map, Set, WeakMap, WeakSet, Array, Object, String, Number, Boolean, RegExp, Error, TypeError, Uint8Array, Intl,
    TextEncoder, TextDecoder, AbortController, encodeURIComponent, decodeURIComponent,
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    HTMLDialogElement: { prototype: {} },
    requestAnimationFrame: (fn) => { fn(0); return 1; },
    cancelAnimationFrame() {},
    performance: { now: () => Date.now() },
    CSS: { escape: (s) => String(s || ""), supports: () => true },
    navigator: { language: "zh-CN", clipboard: { writeText: async () => {} }, userAgent: "Test", maxTouchPoints: 0 },
    location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1", href: "http://127.0.0.1/#/calico", protocol: "http:", host: "127.0.0.1" },
    history: { state: { calicoIdx: 0 }, replaceState() {}, pushState() {} },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    matchMedia: () => ({ matches: false, addEventListener() {}, removeEventListener() {} }),
    innerWidth: 1440, innerHeight: 900,
    document: {
      hidden: false, title: "Calico", activeElement: null,
      documentElement: makeEl("html", "HTML"),
      body: makeEl("body", "BODY"),
      querySelector: (s) => (s === "dialog[open]" ? null : getEl(s)),
      querySelectorAll: () => [],
      getElementById: (id) => getEl("#" + id),
      createElement: (tag) => makeEl("", tag.toUpperCase()),
      createDocumentFragment: () => makeEl("", "#FRAGMENT"),
      createTextNode: (t) => ({ nodeType: 3, textContent: String(t ?? "") }),
      addEventListener() {}, removeEventListener() {},
      dispatchEvent() {},
    },
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    EventSource: class { constructor() {} close() {} addEventListener() {} },
    fetch: async (url, init = {}) => {
      const body = init.body ? JSON.parse(init.body) : null;
      fetchCalls.push({ url: String(url), method: init.method || "GET", body });
      if (String(url).includes("/api/super/say")) {
        if (failNextSay) {
          failNextSay = false;
          return { ok: false, status: 500, headers: { get: () => "application/json" }, text: async () => '{"error":"boom"}' };
        }
        const out = JSON.stringify({ entry: body?.re || "e1", trigger: "t1", picked: !!body?.pick });
        return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => out };
      }
      if (String(url).includes("/api/state")) {
        return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => '{"ok":true,"agents":[],"shells":[],"machines":[]}' };
      }
      if (String(url).includes("/api/super")) {
        return { ok: false, status: 503, headers: { get: () => "application/json" }, text: async () => '{"error":"offline"}' };
      }
      return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => '{"ok":true}' };
    },
  };
  sandbox.window = sandbox;
  sandbox.globalThis = sandbox;

  const hook = [
    ";window.__delTest = {",
    "  DELEGATE_DECISION_COPY,",
    "  delegateDecisionLabel,",
    "  shouldShowDelegateDecisionBtn,",
    "  replyOptsMarkup,",
    "  replyOptsSig,",
    "  patchReplyReceiptInPlace,",
    "  handleQuickOptionClick,",
    "  activePending,",
    "  renderPendingBar,",
    "  pickedReplyOpts,",
    "  setSup(s) { sup = { ...sup, ...s, hasPending: true }; },",
    "  setView(v) { view = v; },",
    "};",
  ].join("\n");
  const idx = appSrc.lastIndexOf("})();");
  assert.ok(idx > 0, label + ": IIFE end");
  const ctx = vm.createContext(sandbox);
  vm.runInContext(i18nSrc, ctx);
  vm.runInContext(appSrc.slice(0, idx) + hook + appSrc.slice(idx), ctx, { filename: label });
  const T = sandbox.__delTest;
  sandbox.CalicoI18n.setLang("zh");
  T.setView("calico");

  const nowIso = new Date().toISOString();

  // 1) Normal >=2 options -> eligible in zh & en, rendered at end after 补充一句.
  const normalCard = { id: "e1", role: "calico", text: "页面排版选哪种风格？", at: nowIso, options: ["紧凑列表", "双栏卡片"] };
  assert.equal(T.shouldShowDelegateDecisionBtn(normalCard, normalCard.options, [normalCard]), true, label + ": normal 2-opt card eligible");
  const zhHtml = T.replyOptsMarkup(normalCard, 0, [normalCard], new Set(["e1"]));
  assert.ok(zhHtml.includes('class="reply-opt reply-opt-delegate" data-opt="就决定交给你了" data-delegate-opt="1"'), label + ": zh delegate button rendered");
  assert.ok(zhHtml.includes('class="reply-delegate-paw"'), label + ": zh delegate button renders tilted paw SVG");
  assert.ok(zhHtml.indexOf("reply-more-btn") < zhHtml.indexOf("reply-opt-delegate"), label + ": delegate chip sits at end of option row after add-note");

  sandbox.CalicoI18n.setLang("en");
  const enHtml = T.replyOptsMarkup(normalCard, 0, [normalCard], new Set(["e1"]));
  assert.ok(enHtml.includes('class="reply-opt reply-opt-delegate" data-opt="Your call" data-delegate-opt="1"'), label + ": en delegate button rendered as Your call");
  sandbox.CalicoI18n.setLang("zh");

  // 2) Single-option, --check, quota-switch, peer-note -> NOT shown.
  assert.equal(T.shouldShowDelegateDecisionBtn({ id: "e2", role: "calico", text: "确认继续", options: ["继续"] }, ["继续"], []), false, label + ": single-opt excluded");
  const checkCard = { id: "e3", role: "calico", text: "请手动核对", check: true };
  assert.ok(!T.replyOptsMarkup(checkCard, 0, [checkCard], new Set(["e3"])).includes("reply-opt-delegate"), label + ": --check card excluded");
  const switchCard = { id: "e4", role: "calico", text: "额度已满", tone: "quota-switch", options: ["切引擎 A", "切引擎 B"], switch_options: [{ label: "切引擎 A", kind: "codex" }, { label: "切引擎 B", kind: "claude" }] };
  assert.equal(T.shouldShowDelegateDecisionBtn(switchCard, switchCard.options, []), false, label + ": quota-switch excluded");
  assert.ok(!T.replyOptsMarkup(switchCard, 0, [switchCard], new Set(["e4"])).includes("reply-opt-delegate"), label + ": quota-switch markup omits delegate");

  // 3) Dedup exemption: existing delegation option (including 就决定交给你了 & Your call & short prefix/suffix variants).
  const dupOptsList = [
    ["方案 A", "就决定交给你了"],
    ["方案 A", "你来定"],
    ["方案 A", "你看着办"],
    ["方案 A", "你来判断"],
    ["方案 A", "听你的"],
    ["方案 A", "交给你"],
    ["方案 A", "由你决定"],
    ["方案 A", "那你拍板吧"],
    ["方案 A", "都可以，你来定"],
    ["方案 A", "都行，交给你了"],
    ["方案 A", "直接交给你就行"],
    ["方案 A", "干脆你决定（推荐）"],
    ["方案 A", "还是由你来定即可"],
    ["Option A", "You decide"],
    ["Option A", "Your call"],
    ["Option A", "Up to you"],
    ["Option A", "Sure, your call (recommended)"],
    ["Option A", "Leave it to you"],
  ];
  for (const opts of dupOptsList) {
    const c = { id: "edup", role: "calico", text: "选一个方案", options: opts };
    assert.equal(T.shouldShowDelegateDecisionBtn(c, opts, [c]), false, label + ": dedup must skip when options include " + JSON.stringify(opts));
  }

  // 3b) Regression (#t37936): long action options that merely mention 你拍板 / 你决定 / 你来定
  //     inside a multi-step plan MUST NOT be misclassified as a standalone delegation button.
  const longPlanOptsList = [
    ["查清缺口先汇报，你拍板再补抽重跑（推荐）", "直接全量重跑"],
    ["先做只读调研并给出对比，你决定后再动手", "暂不处理"],
    ["先出两版草案，你来定选哪一版", "保持现状"],
    ["整理好差异清单后由你判断是否合入", "先放一放"],
    ["先交给你跑一遍回归再看结果", "先跳过"],
    ["Draft two options first, then you decide which to ship", "Keep current"],
    ["Audit first and leave it to you to confirm later", "Skip for now"],
  ];
  for (const opts of longPlanOptsList) {
    const c = { id: "elong", role: "calico", text: "下一步按哪种方式推进？", options: opts };
    assert.equal(T.shouldShowDelegateDecisionBtn(c, opts, [c]), true, label + ": long action option must NOT hide delegate chip: " + JSON.stringify(opts));
    const html = T.replyOptsMarkup(c, 0, [c], new Set([c.id]));
    assert.ok(html.includes('class="reply-opt reply-opt-delegate"'), label + ": markup for long action option renders delegate chip: " + JSON.stringify(opts));
  }

  // 4) Narrowed external approval context: ONLY explicit external approval state (approval_action /
  //    approval_target / approval_options, on the card or its direct quoted approval card) hides
  //    the delegate chip; pure peer: FYI cards and ordinary source_label/source_url cards show it.
  const extOriginEntry = { id: "uext", role: "user", text: "外部群消息", source_label: "Group · #ops", source_url: "https://example.com/msg/1" };
  const peerFyiEvent = { id: "epfyi", role: "event", ref: "peer:sam:schema-sync", text: "Sam 的 Calico 发来知会：字段迁移" };
  const priorApprovalCard = { id: "eapv0", role: "calico", text: "外发草稿 v1", options: ["确认发送", "取消"], approval_action: "feishu_reply" };
  const allCtxEntries = [extOriginEntry, peerFyiEvent, priorApprovalCard];

  const explicitApprovalCards = [
    { name: "approval_action feishu_reply", e: { id: "ea1", role: "calico", text: "草稿如下", options: ["好", "再改"], approval_action: "feishu_reply" } },
    { name: "approval_action forge_comment", e: { id: "ea2", role: "calico", text: "PR 评论草稿", options: ["发表", "取消"], approval_action: "forge_comment", source_url: "https://example.com/pr/9" } },
    { name: "approval_action peer_send", e: { id: "ea3", role: "calico", text: "拟回信给 Sam", options: ["按草稿发回", "先不回"], ref: "peer:sam:ask", approval_action: "peer_send" } },
    { name: "approval_action external", e: { id: "ea4", role: "calico", text: "外发草稿", options: ["发送", "取消"], approval_action: "external" } },
    { name: "approval_target", e: { id: "ea5", role: "calico", text: "外发草稿", options: ["好", "再改"], approval_target: "oc_target_1" } },
    { name: "approval_options", e: { id: "ea6", role: "calico", text: "外发草稿", options: ["好", "再改"], approval_options: ["1"] } },
    { name: "re.entry prior approval card", e: { id: "ea7", role: "calico", text: "调整后的外发草稿", options: ["发这版", "先不发"], re: { entry: "eapv0" } } },
    { name: "re.approval_action", e: { id: "ea8", role: "calico", text: "补充外发草稿", options: ["发这版", "取消"], re: { entry: "uext", approval_action: "peer_send" } } },
    { name: "peer-note tone", e: { id: "ea9", role: "calico", text: "好友便签", tone: "peer-note", ref: "peer:sam:note", options: ["记下", "忽略"] } },
  ];
  for (const tc of explicitApprovalCards) {
    const entries = [...allCtxEntries, tc.e];
    assert.equal(T.shouldShowDelegateDecisionBtn(tc.e, tc.e.options, entries), false, label + ": explicit external approval (" + tc.name + ") must hide delegate chip");
    const html = T.replyOptsMarkup(tc.e, entries.length - 1, entries, new Set([tc.e.id]));
    assert.ok(!html.includes("reply-opt-delegate"), label + ": markup for explicit external approval (" + tc.name + ") omits delegate chip");
  }

  const nonApprovalSourceCards = [
    { name: "pure peer fyi with re.entry", e: { id: "np1", role: "calico", text: "Sam 发来字段迁移知会，是否记录到项目笔记？", ref: "peer:sam:schema-sync", re: { entry: "epfyi" }, options: ["记进笔记", "忽略"] } },
    { name: "plain peer ref without approval_action", e: { id: "np2", role: "calico", text: "收到好友知会同步", ref: "peer:sam", options: ["方案 A", "方案 B"] } },
    { name: "source_label only", e: { id: "np3", role: "calico", text: "看下这条动态怎么排期", options: ["方案 A", "方案 B"], source_label: "GitHub · org/repo#9" } },
    { name: "source_url only", e: { id: "np4", role: "calico", text: "处理这个链接对应的任务", options: ["方案 A", "方案 B"], source_url: "https://example.com/pr/9" } },
    { name: "re.source_label and re.entry non-approval", e: { id: "np5", role: "calico", text: "这条需求先做哪一步？", options: ["方案 A", "方案 B"], re: { entry: "uext", source_label: "Group · #ops", source_url: "https://example.com/msg/1" } } },
  ];
  for (const tc of nonApprovalSourceCards) {
    const entries = [...allCtxEntries, tc.e];
    assert.equal(T.shouldShowDelegateDecisionBtn(tc.e, tc.e.options, entries), true, label + ": non-approval card (" + tc.name + ") must show delegate chip");
    const html = T.replyOptsMarkup(tc.e, entries.length - 1, entries, new Set([tc.e.id]));
    assert.ok(html.includes('class="reply-opt reply-opt-delegate"'), label + ": markup for non-approval card (" + tc.name + ") renders delegate chip");
  }

  // 5) Regular >=2-option cards with formerly filtered action keywords now uniformly show the delegate chip.
  const keywordCards = [
    { name: "发群", e: { id: "hr1", role: "calico", text: "公告已拟好，发群吗？", options: ["发群", "先不发"] } },
    { name: "外发", e: { id: "hr2", role: "calico", text: "对外草稿就绪", options: ["外发", "取消"] } },
    { name: "发版", e: { id: "hr3", role: "calico", text: "v0.4.0 验收完成", options: ["直接发版", "先等等"] } },
    { name: "删除", e: { id: "hr4", role: "calico", text: "清理旧文件", options: ["全部删除", "保留"] } },
    { name: "清空", e: { id: "hr5", role: "calico", text: "缓存已满", options: ["清空缓存", "先不管"] } },
    { name: "合并", e: { id: "hr6", role: "calico", text: "分支检查通过", options: ["合并到 main", "再等等"] } },
    { name: "覆盖", e: { id: "hr7", role: "calico", text: "配置有冲突", options: ["覆盖本地", "保留现有"] } },
    { name: "确认发送", e: { id: "hr8", role: "calico", text: "回复草稿如下", options: ["确认发送", "先不回"] } },
    { name: "付款", e: { id: "hr9", role: "calico", text: "账单 199 元待处理", options: ["确认付款", "暂不支付"] } },
    { name: "topic 发版", e: { id: "hr10", role: "calico", text: "要继续下一步吗？", topic: "正式发版", options: ["继续", "暂停"] } },
    { name: "EN delete", e: { id: "hr11", role: "calico", text: "Remove stale snapshots?", options: ["Delete all", "Keep"] } },
    { name: "EN send", e: { id: "hr12", role: "calico", text: "Draft reply ready", options: ["Send", "Cancel"] } },
    { name: "EN pay", e: { id: "hr13", role: "calico", text: "Invoice ready for checkout", options: ["Pay now", "Skip"] } },
  ];
  for (const tc of keywordCards) {
    assert.equal(T.shouldShowDelegateDecisionBtn(tc.e, tc.e.options, [tc.e]), true, label + ": regular card with keyword (" + tc.name + ") must show delegate chip");
    const html = T.replyOptsMarkup(tc.e, 0, [tc.e], new Set([tc.e.id]));
    assert.ok(html.includes('class="reply-opt reply-opt-delegate"'), label + ": markup for (" + tc.name + ") renders delegate chip");
  }

  // 6) Code-fence prose stays eligible.
  const codeCard = {
    id: "ecode", role: "calico",
    text: "两种写法你更喜欢哪一种？\n" + "\x60\x60\x60js\n// delete unused key\nconst a = 1;\n\x60\x60\x60",
    options: ["写法 A", "写法 B"],
  };
  assert.equal(T.shouldShowDelegateDecisionBtn(codeCard, codeCard.options, [codeCard]), true, label + ": code fence prose stays eligible");

  // 7) Click flow: sends pick=true with 「就决定交给你了」, settles receipt, clears bottom pending bar!
  const card10 = { id: "e10", role: "calico", text: "按钮间距选哪种？", at: nowIso, options: ["宽松 12px", "紧凑 8px"] };
  T.setSup({
    router: { alive: true, status: "idle" },
    entries: [card10],
    pending: [{ id: "e10", at: nowIso, summary: "按钮间距选哪种？", options: ["宽松 12px", "紧凑 8px"], kind: "opt" }],
    pinned: [],
    workers: [],
  });
  T.renderPendingBar();
  assert.equal(T.activePending().length, 1, label + ": pending bar starts with e10");
  assert.equal(getEl("#pending-wrap").hidden, false, label + ": pending bar visible before click");

  const fakeGrp = makeEl("grp-e10");
  fakeGrp.dataset.entry = "e10";
  const fakeDelBtn = makeEl("del-e10", "BUTTON");
  fakeDelBtn.dataset.opt = T.delegateDecisionLabel();
  fakeDelBtn.dataset.delegateOpt = "1";
  fakeDelBtn.closest = (sel) => (sel === ".reply-opt[data-opt]" ? fakeDelBtn : sel === ".reply-opts[data-entry]" ? fakeGrp : null);
  fetchCalls = [];
  await T.handleQuickOptionClick({ target: fakeDelBtn, preventDefault() {} });

  const sayCall = fetchCalls.find((c) => c.url.includes("/api/super/say"));
  assert.ok(sayCall && sayCall.body.pick === true && sayCall.body.re === "e10" && sayCall.body.text === "就决定交给你了",
    label + ": click submits pick=true with 就决定交给你了, got " + JSON.stringify(sayCall));
  assert.equal(T.activePending().length, 0, label + ": pending queue clears e10 immediately after click");
  assert.equal(getEl("#pending-wrap").hidden, true, label + ": bottom pending bar hides at 0 pending");

  const receiptHtml = T.replyOptsMarkup(card10, 0, [card10], new Set());
  assert.ok(receiptHtml.includes('class="reply-receipt"') && receiptHtml.includes("就决定交给你了") && !receiptHtml.includes("reply-opt-delegate"),
    label + ": options row collapses into decision receipt with 就决定交给你了");
  // Opened, the receipt marks what was picked: the option, or the paw when the choice was left to Calico.
  const picked = (e) => [...T.replyOptsMarkup(e, 0, [e], new Set()).matchAll(/<span class="(rr-orig-opt is-picked[^"]*)">(.*?)<\/span>/g)].map((m) => [m[1], m[2].replace(/<svg.*?<\/svg><span>/, "")]);
  const pickedCard = (pick, more) => ({ id: "e10p", role: "calico", text: "三选一", at: nowIso, options: ["方案 A", "方案 B"], pick: { state: "picked", at: nowIso, ...pick }, ...more });
  assert.deepEqual(picked(card10), [["rr-orig-opt is-picked is-delegate", "就决定交给你了"]]);
  assert.deepEqual(picked(pickedCard({ text: "<b>原神，启动！</b>" })), [["rr-orig-opt is-picked is-delegate", "&lt;b&gt;原神，启动！&lt;/b&gt;"]], label + ": a label of my own, escaped");
  assert.deepEqual(picked(pickedCard({ text: "方案 B" })), [["rr-orig-opt is-picked", "✓ 方案 B"]]);
  assert.deepEqual(picked(pickedCard({ state: "custom", text: "我自己写" })), []);
  assert.deepEqual(picked(pickedCard({ text: "已切至 Codex" }, { tone: "quota-switch", switch_options: [{ label: "方案 A" }] })), [], label + ": a switch card resolved elsewhere was not left to Calico");

  // 8) In-place receipt patch (is-sending -> SSE settled) preserves <details> identity for delegate receipts!
  const mkReceiptNode = (sending, textVal) => {
    const valEl = makeEl("", "SPAN"); valEl.textContent = textVal;
    const sumEl = makeEl("", "SUMMARY");
    const node = makeEl("", "DETAILS");
    node.className = "reply-receipt" + (sending ? " is-sending" : "");
    node.dataset.entry = "e10";
    node.querySelector = (s) => (s === ".rr-val" ? valEl : s.includes("summary") ? sumEl : null);
    return node;
  };
  const oldRec = mkReceiptNode(true, "就决定交给你了");
  const newRec = mkReceiptNode(false, "就决定交给你了");
  const patchRes = T.patchReplyReceiptInPlace(oldRec, newRec);
  assert.ok(patchRes && !oldRec.classList.contains("is-sending"), label + ": delegate receipt patches in-place without DOM replacement");

  // 9) English click sends "Your call" and rollback restores state on API failure.
  sandbox.CalicoI18n.setLang("en");
  const card11 = { id: "e11", role: "calico", text: "Which theme?", at: nowIso, options: ["Warm light", "Cool slate"] };
  T.setSup({
    router: { alive: true, status: "idle" },
    entries: [card11],
    pending: [{ id: "e11", at: nowIso, summary: "Which theme?", options: ["Warm light", "Cool slate"], kind: "opt" }],
    pinned: [],
    workers: [],
  });
  const grp11 = makeEl("grp-e11"); grp11.dataset.entry = "e11";
  const btn11 = makeEl("del-e11", "BUTTON");
  btn11.dataset.opt = T.delegateDecisionLabel();
  btn11.closest = (sel) => (sel === ".reply-opt[data-opt]" ? btn11 : sel === ".reply-opts[data-entry]" ? grp11 : null);
  failNextSay = true;
  await T.handleQuickOptionClick({ target: btn11, preventDefault() {} });
  assert.equal(T.pickedReplyOpts.has("e11"), false, label + ": rollback clears pickedReplyOpts on API error");
  assert.equal(T.activePending().length, 1, label + ": rollback restores bottom pending bar on API error");

  fetchCalls = [];
  await T.handleQuickOptionClick({ target: btn11, preventDefault() {} });
  const enSay = fetchCalls.find((c) => c.url.includes("/api/super/say"));
  assert.ok(enSay && enSay.body.pick === true && enSay.body.text === "Your call",
    label + ": EN click submits Your call, got calls=" + JSON.stringify(fetchCalls) + " busy=" + JSON.stringify(grp11.dataset) + " toast=" + getEl("#toast").textContent);
  assert.equal(T.activePending().length, 0, label + ": EN click clears bottom pending bar");

  // 10) An option of a card answered in words is picked from its receipt; refused, the receipt is as it was.
  const card12 = { ...card11, id: "e12", pick: { state: "custom", text: "Neither yet", at: nowIso } };
  T.setSup({ entries: [card12], pending: [] });
  const opt12 = makeEl("opt-e12", "BUTTON"), rec12 = mkReceiptNode(false, "");
  opt12.dataset.opt = "Cool slate";
  rec12.dataset.entry = "e12";
  rec12.querySelectorAll = (s) => (s.includes("button") ? [opt12] : []);
  opt12.closest = (sel) => (sel === ".rr-orig-opt[data-opt]" ? opt12 : sel === ".reply-receipt[data-entry]" ? rec12 : null);
  failNextSay = true;
  await T.handleQuickOptionClick({ target: opt12, preventDefault() {} });
  assert.ok(!T.pickedReplyOpts.has("e12") && !opt12.disabled && !rec12.dataset.busy);
  fetchCalls = [];
  await T.handleQuickOptionClick({ target: opt12, preventDefault() {} });
  const again = fetchCalls.find((c) => c.url.includes("/api/super/say")).body;
  assert.deepEqual([again.pick, again.re, again.text], [true, "e12", "Cool slate"]);
  assert.equal(T.pickedReplyOpts.get("e12").state, "picked");
  // Its options wait while the words are on their way, and take a click once they are there.
  opt12.disabled = true;
  const sent = mkReceiptNode(false, "Neither yet"), sending = mkReceiptNode(true, "Neither yet");
  sending.querySelectorAll = rec12.querySelectorAll;
  assert.ok(T.patchReplyReceiptInPlace(sending, sent) && !opt12.disabled);
}

(async () => {
  await runSuite("web/app.js", webAppSrc, webI18nSrc);
  console.log("ALL DELEGATE DECISION CHIP TESTS PASSED");
})().catch((err) => { console.error(err); process.exit(1); });
`
	out, err := runNodeTest(t, root, script)
	if err != nil {
		t.Fatalf("delegate decision chip JS test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL DELEGATE DECISION CHIP TESTS PASSED") {
		t.Fatalf("missing completion marker:\n%s", string(out))
	}
}
