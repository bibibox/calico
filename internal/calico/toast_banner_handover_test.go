package calico

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func waitRouterLaunchDone(t *testing.T, sp *Super) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		sp.mu.Lock()
		busy := sp.routerLaunching || sp.routerOverlappedClosings > 0 || sp.routerRestartQueued
		sp.mu.Unlock()
		if !busy {
			sp.waitMemorySnapshots(nil)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("router launch goroutine did not finish in time")
}

func TestSuperRestartRouterHandoverMode(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	sockPath := filepath.Join(dir, "herdr.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var (
		mu            sync.Mutex
		routerAlive   = true
		routerStatus  = "idle"
		promptTargets []string
		promptTexts   []string
		closedWS      []string
	)

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				dec := json.NewDecoder(conn)
				enc := json.NewEncoder(conn)
				for {
					var req struct {
						ID     string         `json:"id"`
						Method string         `json:"method"`
						Params map[string]any `json:"params"`
					}
					if err := dec.Decode(&req); err != nil {
						return
					}
					switch req.Method {
					case "agent.list":
						mu.Lock()
						alive, st := routerAlive, routerStatus
						mu.Unlock()
						agents := []map[string]any{}
						if alive {
							agents = append(agents, map[string]any{
								"pane_id":      "w1:p1",
								"name":         routerName,
								"agent":        "claude",
								"agent_status": st,
								"ready":        true,
							})
						}
						_ = enc.Encode(map[string]any{"id": req.ID, "ok": true, "result": map[string]any{"agents": agents}})
					case "agent.prompt":
						target, _ := req.Params["target"].(string)
						text, _ := req.Params["text"].(string)
						mu.Lock()
						promptTargets = append(promptTargets, target)
						promptTexts = append(promptTexts, text)
						mu.Unlock()
						_ = enc.Encode(map[string]any{"id": req.ID, "ok": true, "result": map[string]any{}})
					case "pane.get":
						_ = enc.Encode(map[string]any{
							"id": req.ID, "ok": true,
							"result": map[string]any{"pane": map[string]any{"pane_id": "w1:p1", "workspace_id": "ws-router-1"}},
						})
					case "workspace.list":
						_ = enc.Encode(map[string]any{
							"id": req.ID, "ok": true,
							"result": map[string]any{"workspaces": []map[string]any{{"workspace_id": "ws-router-1", "label": routerLabel}}},
						})
					case "workspace.close":
						wsID, _ := req.Params["workspace_id"].(string)
						mu.Lock()
						closedWS = append(closedWS, wsID)
						mu.Unlock()
						_ = enc.Encode(map[string]any{"id": req.ID, "ok": true, "result": map[string]any{}})
					case "workspace.create":
						// Fail fast in test so ensureRouter goroutine exits immediately without spawning real CLIs.
						_ = enc.Encode(map[string]any{
							"id": req.ID, "ok": false,
							"error": map[string]any{"code": "test_stop", "message": "test stub"},
						})
					default:
						_ = enc.Encode(map[string]any{"id": req.ID, "ok": true, "result": map[string]any{}})
					}
				}
			}(c)
		}
	}()

	srv, sp := newHandoverTestSuper(t)
	srv.herdr = newHerdr(sockPath, "test-hub", dir)
	sp.st.Settings.RouterKind = "claude"
	sp.st.Settings.RouterModel = "claude-sonnet-4-5"

	// 1) Malformed JSON body is rejected with 400.
	rec := engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/restart", `{not-json`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad json status = %d, want 400", rec.Code)
	}

	// 2) handover:true with live idle router triggers RequestHandover (202 mode=handover)
	//    without immediately closing the router workspace.
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/restart", `{"handover":true}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("idle handover restart status = %d, want 202 body=%s", rec.Code, rec.Body.String())
	}
	body := decodeEngineBody(t, rec)
	if body["ok"] != true || body["mode"] != "handover" {
		t.Fatalf("idle handover restart body = %#v, want ok=true mode=handover", body)
	}
	sp.mu.Lock()
	inHandover := sp.handover != nil
	sp.mu.Unlock()
	if !inHandover {
		t.Fatal("handover restart must set sp.handover")
	}
	mu.Lock()
	if len(promptTargets) != 1 || (promptTargets[0] != routerName && promptTargets[0] != "w1:p1") || !strings.Contains(promptTexts[0], "[calico] Handover.") {
		t.Fatalf("handover prompt not delivered: targets=%v texts=%v", promptTargets, promptTexts)
	}
	if len(closedWS) != 0 {
		t.Fatalf("handover restart must not close workspace before finishHandover, closed=%v", closedWS)
	}
	mu.Unlock()

	// 3) Repeat handover:true while handover is in progress -> 409 handover_in_progress.
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/restart", `{"handover":true}`)
	if rec.Code != http.StatusConflict || decodeEngineBody(t, rec)["code"] != "handover_in_progress" {
		t.Fatalf("in-progress handover = %d %s, want 409 handover_in_progress", rec.Code, rec.Body.String())
	}

	// 4) handover:true while router is busy answering -> 409 router_busy.
	sp.mu.Lock()
	sp.handover = nil
	sp.mu.Unlock()
	mu.Lock()
	routerStatus = "working"
	mu.Unlock()
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/restart", `{"handover":true}`)
	if rec.Code != http.StatusConflict || decodeEngineBody(t, rec)["code"] != "router_busy" {
		t.Fatalf("busy router handover = %d %s, want 409 router_busy", rec.Code, rec.Body.String())
	}

	// 5) handover:true while hub is updating -> 503 hub_updating.
	sp.mu.Lock()
	sp.hubUpdating = true
	sp.mu.Unlock()
	mu.Lock()
	routerStatus = "idle"
	mu.Unlock()
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/restart", `{"handover":true}`)
	if rec.Code != http.StatusServiceUnavailable || decodeEngineBody(t, rec)["code"] != "hub_updating" {
		t.Fatalf("hub updating handover = %d %s, want 503 hub_updating", rec.Code, rec.Body.String())
	}
	sp.mu.Lock()
	sp.hubUpdating = false
	sp.mu.Unlock()

	// 6) Fault-recovery / force restart (empty body or {}) bypasses handover guards
	//    even when router is working and a handover is stuck in flight!
	sp.mu.Lock()
	sp.handover = &handover{at: time.Now(), kind: "claude", session: "s-stuck", pct: 50}
	sp.mu.Unlock()
	mu.Lock()
	routerStatus = "working"
	mu.Unlock()
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/restart", `{}`)
	if rec.Code != http.StatusAccepted || decodeEngineBody(t, rec)["mode"] != "restart" {
		t.Fatalf("force restart = %d %s, want 202 mode=restart", rec.Code, rec.Body.String())
	}
	waitRouterLaunchDone(t, sp)
	mu.Lock()
	if len(closedWS) == 0 {
		t.Fatal("force restart must directly close router workspace")
	}
	closedBefore := len(closedWS)
	mu.Unlock()

	// 7) handover:true when router is down -> falls back cleanly to direct RestartRouter.
	sp.mu.Lock()
	sp.handover = nil
	sp.mu.Unlock()
	mu.Lock()
	routerAlive = false
	mu.Unlock()
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/restart", `{"handover":true}`)
	if rec.Code != http.StatusAccepted || decodeEngineBody(t, rec)["mode"] != "restart" {
		t.Fatalf("down router handover fallback = %d %s, want 202 mode=restart", rec.Code, rec.Body.String())
	}
	waitRouterLaunchDone(t, sp)
	mu.Lock()
	if len(closedWS) <= closedBefore {
		t.Fatal("down router fallback must invoke RestartRouter")
	}
	closedBefore = len(closedWS)
	mu.Unlock()

	// 8) handover:true when router status is terminal "failed" -> treated as ErrHandoverRouterDown
	//    and falls back directly to RestartRouter instead of reporting router_busy.
	mu.Lock()
	routerAlive = true
	routerStatus = "failed"
	mu.Unlock()
	rec = engineSwitchRequest(t, srv, http.MethodPost, "/api/super/router/restart", `{"handover":true}`)
	if rec.Code != http.StatusAccepted || decodeEngineBody(t, rec)["mode"] != "restart" {
		t.Fatalf("failed router handover fallback = %d %s, want 202 mode=restart", rec.Code, rec.Body.String())
	}
	waitRouterLaunchDone(t, sp)
	mu.Lock()
	if len(closedWS) <= closedBefore {
		t.Fatal("failed router fallback must invoke RestartRouter")
	}
	mu.Unlock()

	// Ensure clean temp dir before t.Cleanup removes it.
	if _, err := os.Stat(filepath.Join(sp.dir, "router")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestWebToastBannerAndModelHandoverContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const cssSrc = require("./scripts/web-bundle.cjs").readWebAppCSS();
const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");

// 1) CSS contracts: unified top-center .toasts clearance via --toast-top & calm handover bar style
{
  const name = "web/app.css", css = cssSrc;
  assert.ok(css.includes("inset: var(--toast-top, 72px) auto auto 50%;"), name + ": desktop .toasts must anchor top-center honoring --toast-top");
  assert.ok(/\.toasts\s*\{[^}]*transform:\s*translateX\(-50%\);[^}]*align-items:\s*center;/s.test(css), name + ": desktop .toasts must center via translateX(-50%) and align-items: center");
  assert.ok(!css.includes("body.calico-has-notes .toasts"), name + ": .toasts must not split anchors between top-right and body.calico-has-notes");
  assert.ok(!css.includes("body.side-collapsed .toasts"), name + ": .toasts must not jump when sidebar collapses");
  assert.ok(css.includes("inset: max(var(--toast-top, 0px), calc(72px + env(safe-area-inset-top))) max(12px, env(safe-area-inset-right, 0px)) auto max(12px, env(safe-area-inset-left, 0px));\n    transform: none;"), name + ": mobile .toasts must honor --toast-top + safe-area and reset translateX");
  assert.match(css, /\.toasts\[popover\]\s*\{[^}]*transition:\s*opacity \.16s ease, top \.16s ease, display \.16s ease;\s*transition-behavior:\s*allow-discrete;/, name + ": .toasts[popover] must declare transition-behavior separately after transition");
  assert.ok(css.includes(".router-pending-bar.is-handover"), name + ": handover pending bar skin must exist");
  assert.ok(appSrc.includes('dot: "working", human: tx("calico.head.handoverBusy"') && css.includes(".dot:is(.working, .starting, .running, .retrying)::after"),
    name + ": handover uses the shared running state in the header");
}

// 2) i18n bilingual parity for all new keys
function loadI18n() {
  const storage = new Map();
  const win = {
    navigator: { language: "zh-CN", languages: ["zh-CN"] },
    localStorage: { getItem: (k) => storage.get(k) ?? null, setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
    document: { documentElement: { lang: "", dataset: {}, setAttribute() {}, getAttribute: () => null }, title: "Calico", querySelectorAll: () => [], querySelector: () => null, getElementById: () => null },
    addEventListener() {}, dispatchEvent() {},
    console, Math, Date, JSON, Set, Map, RegExp, Object, Array, String, Number, Boolean, Error,
    Intl: { DateTimeFormat: function () { return { resolvedOptions: () => ({ locale: "zh-CN" }) }; } },
  };
  win.window = win;
  win.globalThis = win;
  vm.runInNewContext(i18nSrc, win, { filename: "web/i18n.js" });
  return win.CalicoI18n;
}
const I = loadI18n();
for (const k of [
  "calico.pendingRouterBusy",
  "calico.pendingRouterIdle",
  "calico.pendingRouterModelBusy",
  "calico.pendingRouterModelIdle",
  "calico.pendingRouterHandover",
  "calico.pendingRouterApply",
  "calico.pendingApplyErrBusy",
  "calico.pendingApplyErrInProgress",
  "calico.pendingApplyErrFailed",
]) {
  assert.ok(Object.prototype.hasOwnProperty.call(I.D.zh, k), "missing zh key " + k);
  assert.ok(Object.prototype.hasOwnProperty.call(I.D.en, k), "missing en key " + k);
  const zp = [...I.D.zh[k].matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort();
  const ep = [...I.D.en[k].matchAll(/\{(\w+)\}/g)].map((m) => m[1]).sort();
  assert.deepEqual(zp, ep, "placeholder mismatch for " + k);
}

// 3) Runtime VM verification of toast positioning, banner dedup, and handover-apply flow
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
    hidden: false, disabled: false, checked: false, open: false,
    className: "", title: "",
    style: {
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    dataset: {}, classList: makeClassList(), children: [], selectedOptions: [], options: [],
    scrollTop: 0, scrollHeight: 200, clientHeight: 200, scrollWidth: 400, clientWidth: 400,
    offsetWidth: 400, offsetHeight: 60, offsetParent: {}, isConnected: true,
    _rect: { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 },
    _qs: {}, _qsa: {},
    _popoverOpen: false,
    showPopover() { el._popoverOpen = true; },
    hidePopover() { el._popoverOpen = false; },
    matches(sel) { return sel === ":popover-open" ? el._popoverOpen : false; },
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
    closest() { return null; }, contains() { return false; },
    append(...nodes) {
      for (const n of nodes) {
        if (!n) continue;
        n.parentNode = el;
        el.children.push(n);
      }
      el.firstElementChild = el.children[0] || null;
    },
    remove() {
      if (el.parentNode && Array.isArray(el.parentNode.children)) {
        const i = el.parentNode.children.indexOf(el);
        if (i >= 0) el.parentNode.children.splice(i, 1);
        el.parentNode.firstElementChild = el.parentNode.children[0] || null;
      }
    },
    after() {}, focus() {}, click() {}, scrollIntoView() {},
    showModal() { el.open = true; }, close() { el.open = false; },
    getBoundingClientRect() { return el._rect; },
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
getEl("#v-calico").hidden = false;
getEl("#v-auto").hidden = true;
getEl("#calico-pending-bar").hidden = true;
getEl("#settings-pending-bar").hidden = true;
getEl("#super-search").hidden = true;
getEl("#calico-menu").hidden = true;

let openDialogEl = null;
const ariaNotifies = [];
const docListeners = new Map();
const storage = new Map();
const doc = {
  documentElement: makeEl("html"),
  body: makeEl("body"),
  hidden: false,
  hasFocus: () => true,
  ariaNotify: (msg, opts) => ariaNotifies.push({ msg, opts }),
  createElement: (tag) => makeEl(tag),
  getElementById: (id) => getEl("#" + id),
  querySelector: (sel) => (sel === "dialog[open]" ? openDialogEl : getEl(sel)),
  querySelectorAll: (sel) => (sel === ".menu" ? [getEl("#calico-menu")] : []),
  addEventListener(type, fn) { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
  removeEventListener() {},
  dispatch(type, ev = {}) {
    const e = { type, target: makeEl("doc-target"), defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [], ...ev };
    for (const fn of [...(docListeners.get(type) || [])]) fn(e);
    return e;
  },
};

const fetchCalls = [];
let nextRestartResp = { ok: true, status: 202, data: { ok: true, mode: "handover", pct: 35 } };
let currentSuperResp = {
  router: { alive: true, status: "idle", kind: "agy", model: "gemini-4-carbon-high", pending: true, handover: false, rotate_at: 60 },
  entries: [], pending: [], pinned: [], workers: [],
};

const ctx = {
  console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
  setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
  requestAnimationFrame: (fn) => { fn(Date.now()); return 1; },
  cancelAnimationFrame() {},
  document: doc,
  location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
  history: { state: null, pushState() {}, replaceState() {}, back() {} },
  navigator: { platform: "MacIntel", clipboard: { writeText: async () => {} } },
  isSecureContext: true, innerWidth: 1200, innerHeight: 900,
  visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
  CSS: { escape: (s) => String(s), supports: () => true },
  HTMLDialogElement: { prototype: {} },
  Blob, Uint8Array, TextEncoder, atob, AbortController,
  crypto: { randomUUID: () => "tbh-uuid" },
  performance: { now: () => 0 },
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
  confirm: () => true,
  addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
  fetch: async (url, init = {}) => {
    const body = init.body ? JSON.parse(init.body) : null;
    fetchCalls.push({ url: String(url), method: init.method || "GET", body });
    if (String(url) === "/api/super/settings") {
      const saved = body && body.settings ? body.settings : { router_kind: "antigravity", router_model: "gemini-4-carbon-high" };
      return { ok: true, status: 200, json: async () => ({ settings: saved }) };
    }
    if (String(url) === "/api/super/router/restart") {
      const r = nextRestartResp;
      return { ok: r.ok, status: r.status, json: async () => r.data };
    }
    if (String(url) === "/api/super") {
      return { ok: true, status: 200, json: async () => currentSuperResp };
    }
    return { ok: true, status: 200, json: async () => ({ ok: true }) };
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;

const marker = "  boot();\n})();";
const instrumented = appSrc.replace(
  marker,
  "  askUser = async (q) => confirm(q.title); globalThis.__test = { toast, syncToastTopOffset, renderRouterPendingBars, renderCalicoHead, chpPickModel, setSup: (s) => { sup = normSup(s); }, setView: (v) => { view = v; }, setChpModels: (m) => { chpModelsInfo = m; }, setChpSettings: (s) => { chpSettingsBase = s; chpSettingsLoaded = true; }, clearOptimistic: () => chpClearOptimisticHandover() };\n})();"
);
vm.runInNewContext(instrumented, ctx, { filename: "web/app.js" });
const T = ctx.__test;

(async () => {
  const host = getEl("#toasts");

  // 3a) No banner -> --toast-top stays unset (default desktop 78px)
  getEl("#v-calico .calico-top")._rect = { top: 0, bottom: 60, height: 60, left: 0, right: 1200, width: 1200 };
  T.toast("普通提示");
  assert.equal(host.style.getPropertyValue("--toast-top"), "", "no banner keeps default toast top");
  host.children.length = 0;

  // 3b) Header visible (bottom=103) -> toast shifts to 115px (12px clear gap)
  getEl("#v-calico .calico-top")._rect = { top: 0, bottom: 103, height: 103, left: 0, right: 1200, width: 1200 };
  T.toast("操作提醒");
  assert.equal(host.style.getPropertyValue("--toast-top"), "115px", "toast must clear top chrome by 12px");

  // 3c) Taller header (bottom=136) -> live toast shifts to 148px
  getEl("#v-calico .calico-top")._rect = { top: 0, bottom: 136, height: 136, left: 0, right: 1200, width: 1200 };
  T.syncToastTopOffset();
  assert.equal(host.style.getPropertyValue("--toast-top"), "148px", "toast must clear visible top banners");

  // 3d) Modal dialog open -> --toast-top cleared
  openDialogEl = { open: true };
  T.syncToastTopOffset();
  assert.equal(host.style.getPropertyValue("--toast-top"), "", "open modal dialog clears banner offset");
  openDialogEl = null;

  getEl("#calico-pending-bar").hidden = true;
  getEl("#v-calico .calico-top")._rect = { top: 0, bottom: 60, height: 60, left: 0, right: 1200, width: 1200 };
  host.children.length = 0;

  // 3f) Seamless model pick when router is alive -> NO persistent amber bar, shows calm auto-switch toast & subtle header subline
  T.setView("calico");
  T.setSup({ router: { alive: true, status: "idle", kind: "agy", model: "gemini-4-carbon-high", pending: false, handover: false } });
  T.setChpSettings({ router_kind: "antigravity", router_model: "gemini-4-carbon-high" });
  T.setChpModels({ models: [{ id: "gemini-4-neon-medium", label: "Gemini 4 Neon (Medium)" }] });
  ariaNotifies.length = 0;
  await T.chpPickModel("gemini-4-neon-medium");
  assert.equal(getEl("#calico-pending-bar").hidden, true, "picking model on live router keeps #calico-pending-bar hidden (seamless handover)");
  assert.equal(host.children.length, 1, "picking model on live router shows calm auto-switch toast");
  assert.ok(host.children[0].dataset.msg.includes("Gemini 4 Neon (Medium)") && host.children[0].dataset.msg.includes("空闲后自动无感生效"), "toast informs user of automatic idle handover: " + host.children[0].dataset.msg);
  assert.ok(getEl("#calico-head-model").textContent.includes("空闲后生效"), "header model subline softly indicates pending switch");
  assert.equal(ariaNotifies.length, 1, "still announces model switch politely via ariaNotify");
  host.children.length = 0;

  // 3g) Clicking router-restart-apply sends { handover: true } and transitions header into handover state without amber bar
  fetchCalls.length = 0;
  nextRestartResp = { ok: true, status: 202, data: { ok: true, mode: "handover", pct: 35 } };
  currentSuperResp = {
    router: { alive: true, status: "idle", kind: "agy", model: "gemini-4-carbon-high", pending: true, handover: true, rotate_at: 60 },
    entries: [], pending: [], pinned: [], workers: [],
  };
  const applyBtn = makeEl("apply-btn");
  applyBtn.dataset.act = "router-restart-apply";
  applyBtn.closest = (sel) => (sel === "[data-act]" ? applyBtn : null);
  doc.dispatch("click", { target: applyBtn });
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  const restartCall = fetchCalls.find((c) => c.url === "/api/super/router/restart");
  assert.ok(restartCall, "router-restart-apply must POST /api/super/router/restart");
  assert.deepEqual(restartCall.body, { handover: true }, "router-restart-apply must request handover:true");
  assert.equal(getEl("#calico-pending-bar").hidden, true, "handover transition keeps amber pending bar hidden");
  assert.equal(getEl("#calico-head-human").textContent, "正在整理记忆…", "header trigger must mirror handover status");

  // 3h) Busy rejection (409 router_busy) surfaces friendly toast cleanly
  T.clearOptimistic();
  T.setSup({ router: { alive: true, status: "working", kind: "agy", model: "gemini-4-carbon-high", pending: true, handover: false } });
  T.renderRouterPendingBars();
  assert.equal(getEl("#calico-pending-bar").hidden, true, "pending bar stays hidden even when router is busy");
  nextRestartResp = { ok: false, status: 409, data: { error: "busy", code: "router_busy" } };
  currentSuperResp = {
    router: { alive: true, status: "working", kind: "agy", model: "gemini-4-carbon-high", pending: true, handover: false, rotate_at: 60 },
    entries: [], pending: [], pinned: [], workers: [],
  };
  const busyBtn = makeEl("apply-btn-busy");
  busyBtn.dataset.act = "router-restart-apply";
  busyBtn.closest = (sel) => (sel === "[data-act]" ? busyBtn : null);
  doc.dispatch("click", { target: busyBtn });
  await new Promise((r) => setImmediate(r));
  await new Promise((r) => setImmediate(r));
  assert.equal(busyBtn.disabled, false, "busy rejection must re-enable button");
  assert.equal(host.children.length, 1, "busy rejection must surface friendly toast");
  assert.ok(host.children[0].dataset.msg.includes("回复"), "busy toast explains current turn");
  host.children.length = 0;

  // 3i) Asleep router model switch has no restart bar -> still shows switched toast
  T.setSup({ router: { alive: false, status: "asleep", kind: "agy", model: "gemini-4-carbon-high", pending: false, handover: false } });
  T.setChpSettings({ router_kind: "antigravity", router_model: "gemini-4-carbon-high" });
  currentSuperResp = {
    router: { alive: false, status: "asleep", kind: "agy", model: "gemini-4-neon-medium", pending: false, handover: false, rotate_at: 60 },
    entries: [], pending: [], pinned: [], workers: [],
  };
  await T.chpPickModel("gemini-4-neon-medium");
  assert.equal(getEl("#calico-pending-bar").hidden, true, "asleep router keeps pending bar hidden");
  assert.equal(host.children.length, 1, "asleep router model switch still shows confirmation toast");
  assert.ok(host.children[0].dataset.msg.includes("Gemini 4 Neon (Medium)"));

  // 3j) Force restart (router-restart) still sends {} without handover:true
  fetchCalls.length = 0;
  nextRestartResp = { ok: true, status: 202, data: { ok: true, mode: "restart" } };
  const forceBtn = makeEl("force-restart-btn");
  forceBtn.dataset.act = "router-restart";
  forceBtn.closest = (sel) => (sel === "[data-act]" ? forceBtn : null);
  doc.dispatch("click", { target: forceBtn });
  await new Promise((r) => setImmediate(r));
  const forceCall = fetchCalls.find((c) => c.url === "/api/super/router/restart");
  assert.ok(forceCall, "router-restart must POST /api/super/router/restart");
  assert.deepEqual(forceCall.body, {}, "manual force router-restart must keep empty body {}");

  console.log("toast banner & model handover contracts ok");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("toast/banner/handover frontend contract failed: %v\n%s", err, string(out))
	}
	t.Logf("%s", strings.TrimSpace(string(out)))
}
