package calico

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAgentViewAndWorkerMetadataEffortSerialization(t *testing.T) {
	t.Parallel()

	// 1. cleanEffortForView drops empty and "default" noise while keeping real levels.
	for _, tc := range []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"default", ""},
		{"DEFAULT", ""},
		{" high ", "high"},
		{"xhigh", "xhigh"},
		{"Medium", "Medium"},
	} {
		if got := cleanEffortForView(tc.in); got != tc.want {
			t.Errorf("cleanEffortForView(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// 2. resolveWorkerEffectiveRun synchronizes Model, Effort, and Run across legacy & new records.
	t.Run("resolveWorkerEffectiveRun", func(t *testing.T) {
		m, e, r := resolveWorkerEffectiveRun(&Worker{
			Model:  "claude-opus-4-6",
			Effort: "high",
		})
		if m != "claude-opus-4-6" || e != "high" || r == nil || *r != [2]string{"claude-opus-4-6", "high"} {
			t.Fatalf("unexpected model/effort tuple: model=%q effort=%q run=%v", m, e, r)
		}

		origRun := [2]string{"gpt-5.3-codex", "default"}
		m, e, r = resolveWorkerEffectiveRun(&Worker{Run: &origRun})
		if m != "gpt-5.3-codex" || e != "" || r == nil || *r != [2]string{"gpt-5.3-codex", ""} {
			t.Fatalf("default effort must normalize to empty: model=%q effort=%q run=%v", m, e, r)
		}

		// Deep-copy guarantee on normalizeWorkerViewMeta.
		srcRun := [2]string{"gemini-2.5-pro", "medium"}
		w := Worker{Name: "wk-1", Kind: "gemini", Run: &srcRun}
		cp := w
		normalizeWorkerViewMeta(&cp)
		if cp.Model != "gemini-2.5-pro" || cp.Effort != "medium" || cp.Run == nil || cp.Run == w.Run {
			t.Fatalf("normalizeWorkerViewMeta did not deep-copy or sync fields: %+v", cp)
		}
		cp.Run[1] = "low"
		if w.Run[1] != "medium" {
			t.Fatalf("mutating normalized view Run leaked to source Worker.Run: %q", w.Run[1])
		}
	})

	// 3. stateFromSnapshot backfills AgentView.Model / AgentView.Effort / AgentView.Run from
	// supervised workers even when herdr.Run has no in-memory entry (e.g. after Hub restart).
	t.Run("stateFromSnapshot_backfills_worker_model_and_effort", func(t *testing.T) {
		sp := &Super{
			st: &State{
				Workers: map[string]*Worker{
					"wk-effort": {
						Name:      "wk-effort",
						Kind:      "codex",
						PaneID:    "w1:p1",
						Model:     "gpt-5.3-codex",
						Effort:    "high",
						Status:    "working",
						CreatedAt: time.Now().Add(-2 * time.Minute),
					},
					"wk-default-eff": {
						Name:      "wk-default-eff",
						Kind:      "claude",
						PaneID:    "w2:p1",
						Model:     "claude-sonnet-4-5",
						Effort:    "default",
						Status:    "idle",
						CreatedAt: time.Now().Add(-1 * time.Minute),
					},
				},
			},
		}
		s := &Server{
			herdr: newHerdr("", "test-host", t.TempDir()),
			sup:   sp,
		}
		strPtr := func(v string) *string { return &v }
		snap := herdrSnapshot{
			ws: []Workspace{
				{ID: "w1", Label: "wk-effort", Number: 1},
				{ID: "w2", Label: "wk-default-eff", Number: 2},
			},
			panes: []Pane{
				{ID: "w1:p1", WorkspaceID: "w1", Agent: strPtr("codex"), AgentStatus: "working", Cwd: strPtr("/tmp/repo-a")},
				{ID: "w2:p1", WorkspaceID: "w2", Agent: strPtr("claude"), AgentStatus: "idle", Cwd: strPtr("/tmp/repo-b")},
			},
			agents: []Agent{
				{PaneID: "w1:p1", Name: strPtr("wk-effort")},
				{PaneID: "w2:p1", Name: strPtr("wk-default-eff")},
			},
		}

		ps := s.stateFromSnapshot(context.Background(), snap)
		if !ps.OK || len(ps.Agents) != 2 {
			t.Fatalf("unexpected PaneState: ok=%v len=%d err=%q", ps.OK, len(ps.Agents), ps.Error)
		}
		byName := map[string]AgentView{}
		for _, a := range ps.Agents {
			byName[a.Name] = a
		}

		wk1 := byName["wk-effort"]
		if wk1.Model != "gpt-5.3-codex" || wk1.Effort != "high" || wk1.Run == nil || *wk1.Run != [2]string{"gpt-5.3-codex", "high"} {
			t.Fatalf("wk-effort AgentView mismatch: %+v", wk1)
		}
		raw1, err := json.Marshal(wk1)
		if err != nil {
			t.Fatalf("marshal wk-effort: %v", err)
		}
		if !strings.Contains(string(raw1), `"model":"gpt-5.3-codex"`) || !strings.Contains(string(raw1), `"effort":"high"`) {
			t.Fatalf("wk-effort JSON missing model/effort: %s", raw1)
		}

		wk2 := byName["wk-default-eff"]
		if wk2.Model != "claude-sonnet-4-5" || wk2.Effort != "" {
			t.Fatalf("wk-default-eff should suppress default effort: %+v", wk2)
		}
		raw2, err := json.Marshal(wk2)
		if err != nil {
			t.Fatalf("marshal wk-default-eff: %v", err)
		}
		if strings.Contains(string(raw2), `"effort"`) {
			t.Fatalf("wk-default-eff JSON must omit empty/default effort: %s", raw2)
		}
	})

	// 4. Archived Ended records preserve Model and Effort when set and omit when empty.
	t.Run("ended_history_json", func(t *testing.T) {
		b, err := json.Marshal(Ended{
			ID:     "h1",
			Kind:   "claude",
			Model:  "claude-opus-4-6",
			Effort: "xhigh",
			Ended:  time.Now(),
		})
		if err != nil {
			t.Fatalf("marshal Ended: %v", err)
		}
		if !strings.Contains(string(b), `"model":"claude-opus-4-6"`) || !strings.Contains(string(b), `"effort":"xhigh"`) {
			t.Fatalf("Ended JSON missing model/effort: %s", b)
		}
		bEmpty, err := json.Marshal(Ended{ID: "h2", Kind: "codex", Ended: time.Now()})
		if err != nil {
			t.Fatalf("marshal empty Ended: %v", err)
		}
		if strings.Contains(string(bEmpty), `"model"`) || strings.Contains(string(bEmpty), `"effort"`) {
			t.Fatalf("empty Ended JSON must omit model/effort: %s", bEmpty)
		}
	})
}

func TestWebWorkerDrawerUXAndFriendlyModelMapping(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const topicFixture = require(process.env.CALICO_TOPIC_TEST_HELPER);
const assert = require("assert/strict");

const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const bundle = require("./scripts/web-bundle.cjs");
const webAppSrc = bundle.readWebInlinedAppJS();
const webThreadSrc = bundle.readWebAppThreadJS();
const webCssSrc = bundle.readWebAppCSS();
const webHtmlSrc = fs.readFileSync("web/index.html", "utf8");

// ─── 1. Static HTML / CSS / accessibility contracts in web/ ───
{
  const name = "web/index.html", html = webHtmlSrc;
  assert.ok(html.includes('id="wd-topic-btn"'), name + " must render #wd-topic-btn in .wd-head");
  assert.ok(html.includes('id="wd-topic-menu"'), name + " must render #wd-topic-menu popover");
  assert.ok(
    /<button[^>]*id="wd-topic-btn"[\s\S]*?<\/button>\s*<div[^>]*id="wd-topic-menu"[^>]*popover="auto"/.test(html),
    name + " must place #wd-topic-menu immediately after #wd-topic-btn without extra sibling wrapper",
  );
  const topicPopTag = html.match(/<div[^>]*id="wd-topic-menu"[^>]*>/)?.[0] || "";
  assert.ok(!/role="menu"/.test(topicPopTag), name + " #wd-topic-menu must not misuse role=menu");
  assert.ok(!/aria-haspopup="menu"/.test(html.match(/<button[^>]*id="wd-topic-btn"[^>]*>/)?.[0] || ""), name + " #wd-topic-btn must not misuse aria-haspopup=menu");

  // Slimmed #wd-more-menu: redundant rows & duplicates removed, copyable cwd & low-freq/danger ops kept
  for (const removedId of ["wd-mp-tags", "wd-mp-meta", "wd-mp-summary", "wd-mp-interject", "wd-mp-thread"]) {
    assert.ok(!html.includes('id="' + removedId + '"'), name + " must remove redundant #" + removedId + " from #wd-more-menu");
  }
  for (const keptId of ["wd-mp-cwd", "wd-mp-screen", "wd-mp-log", "wd-mp-widen", "wd-mp-popout", "wd-mp-interrupt", "wd-mp-stop"]) {
    assert.ok(html.includes('id="' + keptId + '"'), name + " must retain #" + keptId + " in #wd-more-menu");
  }
}

{
  const name = "web/app.css", css = webCssSrc;
  assert.ok(css.includes(".eng-meta") && css.includes(".eng-ico") && css.includes(".eng-model") && css.includes(".eng-effort"), name + " must style unified .eng-meta badge");
  assert.ok(css.includes("width: 13px; height: 13px;") && css.includes("currentColor"), name + " engine SVG icons must stay 12-13px monochrome currentColor");
  assert.ok(css.includes(".wd-topic-btn") && css.includes(".wd-topic-pop[popover]") && css.includes(".wd-topic-item"), name + " must style topbar linked topic trigger and popover");
  assert.ok(css.includes("position-try-fallbacks: flip-block, flip-inline, flip-block flip-inline;"), name + " popover anchor positioning must define flip fallbacks");
  assert.ok(css.includes(":root[data-theme=\"dark\"] .wd-topic-btn") && css.includes(":root[data-theme=\"dark\"] .wd-topic-pop[popover]"), name + " must theme linked topic trigger and popover for dark mode");
  assert.ok(css.includes("@media (max-width: 1000px) and (min-width: 761px)") && css.includes(".wd-topic-btn { max-width: 136px; }"), name + " must constrain .wd-topic-btn width on iPad viewports");
  assert.ok(css.includes(".wd-topic-btn { max-width: 108px;") && css.includes(".wd-topic-btn { max-width: 90px;") && css.includes(".wd-head.has-back .wd-topic-btn { max-width: 78px; }"), name + " must constrain .wd-topic-btn width on mobile/narrow viewports");
}

// ─── 2. Runtime VM harness supporting popover, focus, keyboard nav & innerHTML parsing ───
function createHarness(bundlePath, src) {
  let focusedEl = null;
  const docListeners = new Map();
  const winListeners = new Map();
  const copiedTexts = [];

  function makeClassList(el) {
    const set = new Set();
    const sync = () => { el._className = [...set].join(" "); };
    return {
      _setFromString(s) { set.clear(); for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c); sync(); },
      add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
      remove: (...cs) => { for (const c of cs) if (c) set.delete(c); sync(); },
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
      contains: (c) => set.has(c),
      toString: () => [...set].join(" "),
    };
  }
  function decodeAttr(s) {
    return String(s || "").replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&#39;/g, "'").replace(/&amp;/g, "&");
  }
  function stripTags(html) {
    return String(html || "").replace(/<[^>]*>/g, "");
  }
  function parseHtmlInto(parent, html) {
    parent.children = [];
    const s = String(html || "");
    const tokRe = /(<\/?[a-zA-Z][a-zA-Z0-9-]*[^>]*>)|([^<]+)/g;
    const stack = [parent];
    let m;
    while ((m = tokRe.exec(s))) {
      if (m[2] !== undefined) {
        const cur = stack[stack.length - 1];
        cur._rawText = (cur._rawText || "") + decodeAttr(m[2]);
        continue;
      }
      const full = m[1];
      const tagM = full.match(/^<(\/?)([a-zA-Z][a-zA-Z0-9-]*)([\s\S]*?)(\/?)>$/);
      if (!tagM) continue;
      const isClose = tagM[1] === "/";
      const tag = tagM[2].toUpperCase();
      const attrStr = tagM[3] || "";
      const isSelf = tagM[4] === "/" || tag === "IMG" || tag === "INPUT" || tag === "BR" || tag === "HR" || tag === "PATH" || tag === "CIRCLE" || tag === "RECT" || tag === "LINE";
      if (isClose) {
        if (stack.length > 1) stack.pop();
        continue;
      }
      const node = makeEl("", tag);
      const attrRe = /([a-zA-Z0-9:-]+)(?:="([^"]*)")?/g;
      let am;
      while ((am = attrRe.exec(attrStr))) {
        node.setAttribute(am[1], am[2] !== undefined ? decodeAttr(am[2]) : "");
      }
      const top = stack[stack.length - 1];
      top.appendChild(node);
      if (!isSelf) stack.push(node);
    }
  }
  function matchesSimple(node, sel) {
    if (!node || !sel) return false;
    for (const rawPart of sel.split(",")) {
      const part = rawPart.trim();
      if (!part) continue;
      if (part === ":popover-open") {
        if (node._popoverOpen) return true;
        continue;
      }
      let ok = true;
      let rest = part;
      const attrMatches = [];
      rest = rest.replace(/\[([^\]]+)\]/g, (_, inner) => { attrMatches.push(inner); return ""; });
      const idM = rest.match(/#([a-zA-Z0-9_-]+)/);
      if (idM) { if (node.id !== idM[1]) ok = false; rest = rest.replace(idM[0], ""); }
      const clsMatches = rest.match(/\.[a-zA-Z0-9_-]+/g) || [];
      for (const cm of clsMatches) {
        if (!node.classList?.contains(cm.slice(1))) ok = false;
        rest = rest.replace(cm, "");
      }
      if (rest && rest !== "*" && node.tagName !== rest.toUpperCase()) ok = false;
      for (const am of attrMatches) {
        const eq = am.indexOf("=");
        if (eq >= 0) {
          const k = am.slice(0, eq).trim();
          const v = am.slice(eq + 1).trim().replace(/^["']|["']$/g, "");
          if (node.getAttribute(k) !== v) ok = false;
        } else if (!node.hasAttribute(am.trim())) {
          ok = false;
        }
      }
      if (ok) return true;
    }
    return false;
  }
  function collect(root, pred, out = []) {
    for (const ch of root.children || []) {
      if (pred(ch)) out.push(ch);
      collect(ch, pred, out);
    }
    return out;
  }

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    let _innerHTML = "";
    let _rawText = "";
    const el = {
      id, tagName, value: "",
      _className: "",
      _popoverOpen: false,
      hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      title: "", href: "", src: "",
      dataset: {},
      children: [],
      selectedOptions: [], options: [],
      scrollTop: 0, scrollHeight: 800, clientHeight: 600, scrollWidth: 400, clientWidth: 1120,
      offsetWidth: 220, offsetHeight: 160, offsetLeft: 0, offsetParent: {}, isConnected: true,
      _qs: {}, _qsa: {},
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get textContent() {
        if (el.children.length) return el.children.map((c) => c.textContent).join("");
        return _rawText;
      },
      set textContent(v) {
        const s = String(v ?? "");
        _rawText = s;
        _innerHTML = s;
        el.children = [];
      },
      get innerHTML() { return _innerHTML; },
      set innerHTML(v) {
        const s = String(v ?? "");
        _innerHTML = s;
        _rawText = stripTags(s);
        parseHtmlInto(el, s);
      },
      get childElementCount() { return el.children.length; },
      get firstElementChild() { return el.children[0] || null; },
      style: {
        top: "", right: "", left: "", bottom: "", width: "", maxWidth: "", transform: "", opacity: "", transition: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener(type, fn) { const l = listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
      dispatch(type, ev = {}) {
        const e = {
          type, target: ev.target || el, currentTarget: el,
          key: ev.key || "", newState: ev.newState || "",
          defaultPrevented: false,
          preventDefault() { this.defaultPrevented = true; },
          stopPropagation() {},
          ...ev,
        };
        for (const fn of [...(listeners.get(type) || [])]) fn(e);
        return e;
      },
      matches(sel) { return matchesSimple(el, sel); },
      closest(sel) {
        let cur = el;
        while (cur) {
          if (matchesSimple(cur, sel)) return cur;
          cur = cur.parentNode || cur.parentElement;
        }
        return null;
      },
      contains(node) {
        let cur = node;
        while (cur) {
          if (cur === el) return true;
          cur = cur.parentNode || cur.parentElement;
        }
        return false;
      },
      querySelector(sel) {
        if (el._qs[sel]) return el._qs[sel];
        const hits = collect(el, (n) => matchesSimple(n, sel));
        if (hits.length) return hits[0];
        const c = makeEl(id + ":" + sel);
        el._qs[sel] = c;
        return c;
      },
      querySelectorAll(sel) {
        if (el._qsa[sel]) return el._qsa[sel];
        return collect(el, (n) => matchesSimple(n, sel));
      },
      setAttribute(k, v) {
        const sv = String(v);
        attrs.set(k, sv);
        if (k === "id") el.id = sv;
        if (k === "class") el.classList._setFromString(sv);
        if (k === "title") el.title = sv;
        if (k === "href") el.href = sv;
        if (k === "hidden") el.hidden = true;
        if (k.startsWith("data-")) {
          const prop = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
          el.dataset[prop] = sv;
        }
      },
      getAttribute(k) {
        if (k === "title" && !attrs.has(k)) return el.title;
        return attrs.has(k) ? attrs.get(k) : null;
      },
      removeAttribute(k) { attrs.delete(k); if (k === "title") el.title = ""; },
      hasAttribute(k) { return attrs.has(k); },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") { n.parentNode = el; n.parentElement = el; el.children.push(n); } },
      appendChild(c) { c.parentNode = el; c.parentElement = el; el.children.push(c); return c; },
      insertBefore(n, ref) { n.parentNode = el; n.parentElement = el; const i = ref ? el.children.indexOf(ref) : -1; if (i >= 0) el.children.splice(i, 0, n); else el.children.push(n); return n; },
      removeChild(c) { const i = el.children.indexOf(c); if (i >= 0) el.children.splice(i, 1); c.parentNode = null; c.parentElement = null; return c; },
      remove() { if (el.parentNode) el.parentNode.removeChild(el); },
      after() {},
      focus() { focusedEl = el; },
      blur() { if (focusedEl === el) focusedEl = null; },
      click() { el.dispatch("click"); },
      scrollIntoView() {},
      showPopover() {
        el._popoverOpen = true;
        el.dispatch("toggle", { newState: "open" });
      },
      hidePopover() {
        const was = el._popoverOpen;
        el._popoverOpen = false;
        if (was) el.dispatch("toggle", { newState: "closed" });
      },
      showModal() { el.open = true; },
      close() { el.open = false; },
      getBoundingClientRect() { return { top: 48, bottom: 80, left: 720, right: 860, width: 140, height: 32 }; },
    };
    el.classList = makeClassList(el);
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }

  const bySel = new Map();
  function getEl(sel) {
    if (!bySel.has(sel)) {
      const id = sel.startsWith("#") ? sel.slice(1) : sel;
      const el = makeEl(id);
      el.parentElement = makeEl(id + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  }
  for (const [formSel, inputSel] of [
    ["#super-composer", "#super-input"],
    ["#composer", "#input"],
    ["#x-composer", "#x-input"],
    ["#td-composer", "#td-input"],
    ["#wd-composer", "#wd-input"],
  ]) {
    const f = getEl(formSel);
    f._qs["textarea"] = getEl(inputSel);
    f._qs[".send"] = makeEl(formSel + " .send");
    f._qs[".files"] = makeEl(formSel + " .files");
    f._qs[".attach"] = makeEl(formSel + " .attach");
    f._qs['input[type="file"]'] = makeEl(formSel + " input[type=file]");
  }
  getEl("#re-draft")._qs[".re-t"] = makeEl("#re-draft .re-t");
  getEl("#re-draft")._qs["button"] = makeEl("#re-draft button");
  getEl("#wd-topic-menu").appendChild(getEl("#wd-topic-list"));
  getEl("#wd-more-menu").appendChild(getEl("#wd-mp-info"));
  getEl("#wd-mp-info").appendChild(getEl("#wd-mp-cwd"));
  getEl("#wd-mp-cwd").appendChild(getEl("#wd-mp-cwd-text"));
  getEl("#wd-topic-btn").hidden = true;
  getEl("#wd-topic-count").hidden = true;
  getEl("#worker-drawer").hidden = true;
  getEl("#thread-drawer").hidden = true;
  getEl("#file-view").hidden = true;
  getEl("#super-search").hidden = true;
  getEl("#calico-menu").hidden = true;
  getEl("#wd-model").hidden = true;
  getEl("#d-model").hidden = true;

  const storage = new Map();
  const doc = {
    documentElement: makeEl("html"),
    body: makeEl("body"),
    hidden: false,
    get activeElement() { return focusedEl; },
    hasFocus: () => true,
    createElement: (tag) => makeEl(tag, tag.toUpperCase()),
    createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener(type, fn) { if (!docListeners.has(type)) docListeners.set(type, []); docListeners.get(type).push(fn); },
    removeEventListener(type, fn) { const l = docListeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    dispatch(type, ev = {}) {
      const e = { type, key: ev.key || "", target: ev.target || doc.body, preventDefault() {}, stopPropagation() {}, ...ev };
      for (const fn of [...(docListeners.get(type) || [])]) fn(e);
      return e;
    },
  };

  const okJSON = (data) => {
    const raw = JSON.stringify(data);
    return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => raw, json: async () => data };
  };

  const ctx = {
    console, Math, Date, JSON, Set, Map, RegExp, Error, Promise, URL, URLSearchParams, Object, Array, Number, String, Boolean,
    setTimeout: () => 1, clearTimeout() {}, setInterval: () => 1, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame() {},
    document: doc,
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: {
      platform: "Linux", language: "zh-CN", languages: ["zh-CN"],
      clipboard: { writeText: async (s) => { copiedTexts.push(String(s)); } },
    },
    isSecureContext: true, innerWidth: 1440, innerHeight: 900,
    visualViewport: { height: 900, offsetTop: 0, addEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    HTMLElement: { prototype: { showPopover() {} } },
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "ux-uuid" }, performance: { now: () => 1000 },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    ResizeObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    Intl,
    addEventListener(type, fn) { if (!winListeners.has(type)) winListeners.set(type, []); winListeners.get(type).push(fn); },
    removeEventListener() {},
    dispatchEvent(ev) { for (const fn of [...(winListeners.get(ev.type) || [])]) fn(ev); },
    fetch: async (url) => {
      const u = String(url);
      if (u.startsWith("/api/models?")) return okJSON({ models: [], efforts: [] });
      return okJSON({ ok: true, agents: [], shells: [], machines: [], sessions: [], messages: [] });
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const marker = "  boot();\n})();";
  const instrumented = src.replace(
    marker,
    "  globalThis.__test = {"
    + " friendlyModelDisplay, friendlyCatalogModelName, renderEngineModelBadge, engineGlyph, engineDisplayName,"
    + " computeWorkerThreadMap, syncWorkerDrawerMeta, openWorkerDrawer, closeWorkerDrawer,"
    + " syncWdLinkedTopics, isWdTopicMenuOpen, closeWdTopicMenu,"
    + " itemSpec, renderHistHead, renderSessions, renderHead, renderCalicoHead,"
    + " setState: (s) => { state = { agents: [], shells: [], machines: [], ...s }; },"
    + " setSup: (s) => { sup = normSup(s); },"
    + " setHistory: (list) => { hist = list; },"
    + " setModels: (k, info) => { modelInfoResolved[k + '@'] = info; },"
    + " setPlugin: (p) => { pluginById.set(p.id, p); },"
    + " setView: (v) => { view = v; },"
    + " setCurrent: (id) => { current = id; },"
    + " getActiveThreadRoot: () => activeThreadRoot,"
    + " getActiveWorkerKey: () => activeWorkerKey,"
    + " getWdLinkedThreads: () => wdLinkedThreads"
    + " };\n})();",
  );
  topicFixture.install(ctx);
  vm.runInNewContext(topicFixture.instrument(instrumented), ctx, { filename: bundlePath });
  vm.runInNewContext(webThreadSrc, ctx, { filename: bundlePath + ":thread" });
  return { T: ctx.__test, I: ctx.CalicoI18n, getEl, doc, copiedTexts, getFocused: () => focusedEl };
}

{
  const bundleName = "web/app.js", bundleSrc = webAppSrc;
  const { T, I, getEl, doc, copiedTexts, getFocused } = createHarness(bundleName, bundleSrc);

  // ─── 3. Friendly model name mapping unit tests (#t32824) ───
  I.setLang("zh");

  // 3a) Rule 1: catalog label / displayName takes precedence
  const catInfo = {
    models: [
      { id: "vendor:1:custom-x-261118", label: "Custom X Pro" },
      { id: "vendor:2:custom-y", displayName: "Display Y (High)" },
      { id: "vendor:3:custom-z", display_name: "Display Z" },
    ],
  };
  assert.equal(T.friendlyModelDisplay("vendor:1:custom-x-261118", { info: catInfo }).name, "Custom X Pro", bundleName + ": catalog label wins");
  const catDispY = T.friendlyModelDisplay("vendor:2:custom-y", { info: catInfo, effort: "high", keepEffortInName: false });
  assert.equal(catDispY.name, "Display Y", bundleName + ": catalog displayName wins and strips duplicate (High) when effort shown separately");
  assert.equal(catDispY.effort, "high");
  assert.equal(T.friendlyModelDisplay("vendor:3:custom-z", { info: catInfo }).name, "Display Z", bundleName + ": catalog display_name wins");

  // 3a-edge) Catalog label / display_name cleaning: raw lowercase, dated & connector-polluted catalog names must be cleaned without dropping rawId hover title
  const rawCatInfo = {
    models: [
      { id: "gateway:1:gemini-4-neon-261118", label: "gemini-4-neon 261118" },
      { id: "gateway:2:gemini-4-neon-261118", display_name: "gemini-4-neon 261118" },
      { id: "gateway:3:gemini-4-neon-2026-11-18", displayName: "gemini-4-neon 2026-11-18" },
      { id: "gateway:4:model-omega-261118", label: "Model Omega 261118" },
      { id: "gateway:5:gpt-5.3-codex-261118", display_name: "gpt-5.3-codex 261118" },
      { id: "gateway:6:claude-opus-4-6-20250514", label: "claude-opus-4-6 20250514" },
      { id: "gateway:7:gemini-4-neon_reasoning_xhigh", label: "gemini-4-neon reasoning xhigh 261118" },
      { id: "gateway:8:gemini-4-neon_reasoning_xhigh", label: "Gemini 4 Neon Reasoning (XHigh)" },
      { id: "gateway:9:gemini-4-neon_tiered_high", display_name: "Gemini 4 Neon (Tiered High)" },
      { id: "gateway:10:custom-x-261118", label: "Custom X Pro (261118)" },
      { id: "claude-sonnet-4", label: "Claude Sonnet 4" },
      { id: "Auto", label: "Doubao Auto" },
      { id: "gemini-pro-orchestrator", label: "Orchestrator (Neon)" },
    ],
  };
  for (const [id, opts, wantName, wantEff] of [
    ["gateway:1:gemini-4-neon-261118", { info: rawCatInfo }, "Gemini 4 Neon", ""],
    ["gateway:2:gemini-4-neon-261118", { info: rawCatInfo }, "Gemini 4 Neon", ""],
    ["gateway:3:gemini-4-neon-2026-11-18", { info: rawCatInfo }, "Gemini 4 Neon", ""],
    ["gateway:4:model-omega-261118", { info: rawCatInfo }, "Model Omega", ""],
    ["gateway:5:gpt-5.3-codex-261118", { info: rawCatInfo }, "GPT-5.3 Codex", ""],
    ["gateway:6:claude-opus-4-6-20250514", { info: rawCatInfo }, "Opus 4.6", ""],
    ["gateway:7:gemini-4-neon_reasoning_xhigh", { info: rawCatInfo, keepEffortInName: false }, "Gemini 4 Neon", "xhigh"],
    ["gateway:7:gemini-4-neon_reasoning_xhigh", { info: rawCatInfo, keepEffortInName: true }, "Gemini 4 Neon (XHigh)", "xhigh"],
    ["gateway:8:gemini-4-neon_reasoning_xhigh", { info: rawCatInfo, keepEffortInName: false }, "Gemini 4 Neon", "xhigh"],
    ["gateway:8:gemini-4-neon_reasoning_xhigh", { info: rawCatInfo, keepEffortInName: true }, "Gemini 4 Neon (XHigh)", "xhigh"],
    ["gateway:9:gemini-4-neon_tiered_high", { info: rawCatInfo, keepEffortInName: false }, "Gemini 4 Neon", "high"],
    ["gateway:9:gemini-4-neon_tiered_high", { info: rawCatInfo, keepEffortInName: true }, "Gemini 4 Neon (High)", "high"],
    ["gateway:10:custom-x-261118", { info: rawCatInfo }, "Custom X Pro", ""],
    ["claude-sonnet-4", { info: rawCatInfo }, "Claude Sonnet 4", ""],
    ["Auto", { info: rawCatInfo }, "Doubao Auto", ""],
    ["gemini-pro-orchestrator", { info: rawCatInfo }, "Orchestrator (Neon)", ""],
  ]) {
    const res = T.friendlyModelDisplay(id, opts);
    assert.equal(res.name, wantName, bundleName + ": cleaned catalog friendlyModelDisplay(" + id + ").name");
    assert.equal(res.effort, wantEff, bundleName + ": cleaned catalog friendlyModelDisplay(" + id + ").effort");
    assert.equal(res.rawId, id, bundleName + ": cleaned catalog preserves rawId for hover title");
    assert.equal(res.fromCatalog, true, bundleName + ": cleaned catalog sets fromCatalog=true");
  }
  assert.equal(
    T.friendlyCatalogModelName({ id: "gateway:1:gemini-4-neon-261118", label: "gemini-4-neon 261118" }),
    "Gemini 4 Neon",
    bundleName + ": friendlyCatalogModelName cleans raw lowercase dated label",
  );
  assert.equal(
    T.friendlyCatalogModelName({ id: "gateway:2:gemini-4-neon-261118", display_name: "gemini-4-neon 261118" }),
    "Gemini 4 Neon",
    bundleName + ": friendlyCatalogModelName cleans raw lowercase dated display_name",
  );
  assert.equal(
    T.friendlyCatalogModelName({ id: "gateway:7:gemini-4-neon_reasoning_xhigh", label: "gemini-4-neon reasoning xhigh 261118" }),
    "Gemini 4 Neon (XHigh)",
    bundleName + ": friendlyCatalogModelName strips reasoning connector and date while keeping canonical (XHigh)",
  );

  // 3b) Rule 2: routing prefix, date/version stamp, duplicate effort, effort connector stripping & public model mappings
  for (const [raw, opts, wantName, wantEff] of [
    ["claude-opus-4-6", {}, "Opus 4.6", ""],
    ["claude-sonnet-4-5", {}, "Sonnet 4.5", ""],
    ["claude-haiku-4-5", {}, "Haiku 4.5", ""],
    ["claude-3-5-sonnet-20241022", {}, "Sonnet 3.5", ""],
    ["gpt-5.3-codex", {}, "GPT-5.3 Codex", ""],
    ["gemini-2.5-pro", {}, "Gemini 2.5 Pro", ""],
    ["gemini-2.5-flash-preview-05-20", {}, "Gemini 2.5 Flash", ""],
    ["deepseek-v3", {}, "DeepSeek V3", ""],
    ["deepseek-r1", {}, "DeepSeek R1", ""],
    ["r1", {}, "R1", ""],
    ["gateway:prod:claude-opus-4-6-20250514", {}, "Opus 4.6", ""],
    ["provider/ns:99:gpt-5.3-codex-261118-latest", {}, "GPT-5.3 Codex", ""],
    ["claude-opus-4-6-high", { effort: "high", keepEffortInName: false }, "Opus 4.6", "high"],
    ["gpt-5.3-codex-xhigh", { effort: "xhigh", keepEffortInName: false }, "GPT-5.3 Codex", "xhigh"],
    ["claude-sonnet-4-5-medium", { effort: "medium", keepEffortInName: false }, "Sonnet 4.5", "medium"],
    ["claude-haiku-4-5-low", { effort: "low", keepEffortInName: false }, "Haiku 4.5", "low"],
    ["gemini-4-neon_reasoning_xhigh", { keepEffortInName: false }, "Gemini 4 Neon", "xhigh"],
    ["gemini-4-neon_reasoning_xhigh", { keepEffortInName: true }, "Gemini 4 Neon (XHigh)", "xhigh"],
    ["gemini-4-neon_thinking_high", { keepEffortInName: false }, "Gemini 4 Neon", "high"],
    ["gemini-4-neon_effort_medium", { keepEffortInName: false }, "Gemini 4 Neon", "medium"],
    ["gemini-4-neon_tiered_xhigh", { keepEffortInName: false }, "Gemini 4 Neon", "xhigh"],
    ["gemini-4-neon_tiered_reasoning_xhigh", { keepEffortInName: false }, "Gemini 4 Neon", "xhigh"],
    ["gpt-5.3-codex_reasoning_effort_high", { keepEffortInName: false }, "GPT-5.3 Codex", "high"],
    ["gateway:7:gemini-4-neon-261118_reasoning_xhigh", { keepEffortInName: false }, "Gemini 4 Neon", "xhigh"],
    ["gateway:7:gemini-4-neon_reasoning_xhigh-261118", { keepEffortInName: false }, "Gemini 4 Neon", "xhigh"],
    ["provider/gemini-4-neon_reasoning:xhigh", { keepEffortInName: false }, "Gemini 4 Neon", "xhigh"],
    ["provider/gemini-4-neon_thinking[effort=high]", { keepEffortInName: false }, "Gemini 4 Neon", "high"],
    ["gemini-4-neon_xhigh_reasoning", { keepEffortInName: false }, "Gemini 4 Neon", "xhigh"],
    ["claude-opus-4-6-thinking-max", { keepEffortInName: false }, "Opus 4.6", "max"],
    ["claude-3-7-sonnet-thinking", {}, "Sonnet 3.7 Thinking", ""],
    ["qwen-max", {}, "Qwen Max", ""],
    ["acme-coder-v2-turbo", {}, "Acme Coder V2 Turbo", ""],
    ["claude-opus-4-6", { effort: "default" }, "Opus 4.6", ""],
  ]) {
    const res = T.friendlyModelDisplay(raw, opts);
    assert.equal(res.name, wantName, bundleName + ": friendlyModelDisplay(" + raw + ").name");
    assert.equal(res.effort, wantEff, bundleName + ": friendlyModelDisplay(" + raw + ").effort");
  }
  assert.equal(
    T.friendlyCatalogModelName("gemini-4-neon_reasoning_xhigh"),
    "Gemini 4 Neon (XHigh)",
    bundleName + ": friendlyCatalogModelName strips reasoning connector before effort",
  );
  assert.equal(
    T.friendlyCatalogModelName("gemini-4-neon_reasoning_xhigh", { keepEffortInName: false }),
    "Gemini 4 Neon",
    bundleName + ": friendlyCatalogModelName(keepEffortInName=false) strips reasoning + effort",
  );

  // Reasoning connector + effort badge renders clean model name + effort while preserving raw ID in hover title
  const bConn = T.renderEngineModelBadge({ kind: "gemini", model: "gateway:9:gemini-4-neon_reasoning_xhigh" });
  assert.equal(bConn.modelName, "Gemini 4 Neon", bundleName + ": badge strips reasoning connector from modelName");
  assert.equal(bConn.effort, "xhigh");
  assert.equal(bConn.effortLabel, "很高");
  assert.equal(bConn.text, "Gemini 4 Neon · 很高");
  assert.ok(!bConn.text.includes("Reasoning") && !bConn.html.includes("Reasoning"), bundleName + ": badge omits residual Reasoning");
  assert.ok(bConn.tip.includes("Gemini") && bConn.tip.includes("Gemini 4 Neon") && bConn.tip.includes("gateway:9:gemini-4-neon_reasoning_xhigh"), bundleName + ": badge hover title preserves engine name, model name, and raw model ID: " + bConn.tip);
  assert.ok(bConn.html.includes('title="Gemini · Gemini 4 Neon · gateway:9:gemini-4-neon_reasoning_xhigh · 很高"'), bundleName + ": outer .eng-meta title holds full tooltip");
  assert.ok(bConn.html.includes('<span class="eng-model">Gemini 4 Neon</span>'), bundleName + ": .eng-model does not override outer tooltip with bare rawModelId");

  // Leading bracketed prefix cleaning + graceful fallback + tooltip preserving raw catalog label
  const prefInfo = {
    default: "team-plan:1:gemini-4-neon-261118",
    models: [
      { id: "team-plan:1:gemini-4-neon-261118", label: "[Team Workspace] gemini-4-neon 261118" },
      { id: "team-plan:2:gemini-4-neon-261118", label: "[Only Prefix]" },
      { id: "team-plan:3:gemini-4-neon-latest-version", label: "[Team Workspace] gemini-4-neon latest-version" },
    ],
  };
  const bPref = T.renderEngineModelBadge({ kind: "gemini", model: "team-plan:1:gemini-4-neon-261118", info: prefInfo });
  assert.equal(bPref.modelName, "Gemini 4 Neon", bundleName + ": strips leading [Team Workspace] prefix and maps slug");
  assert.equal(bPref.text, "Gemini 4 Neon", bundleName + ": compact badge omits leading org tag and date");
  assert.ok(bPref.tip.includes("Gemini") && bPref.tip.includes("[Team Workspace] gemini-4-neon 261118") && bPref.tip.includes("team-plan:1:gemini-4-neon-261118"), bundleName + ": tooltip retains engine, original catalog label, and raw ID: " + bPref.tip);
  assert.ok(bPref.html.includes('<span class="eng-model">Gemini 4 Neon</span>'), bundleName + ": .eng-model has no overriding title attribute");
  const bFallback = T.renderEngineModelBadge({ kind: "gemini", model: "team-plan:2:gemini-4-neon-261118", info: prefInfo });
  assert.equal(bFallback.modelName, "Gemini 4 Neon", bundleName + ": empty-after-strip label gracefully falls back to normalizeModelSlug + formatPublicModelSlug");
  assert.ok(bFallback.tip.includes("Gemini") && bFallback.tip.includes("team-plan:2:gemini-4-neon-261118"), bundleName + ": fallback tooltip retains engine and raw ID");
  const bLatestVer = T.renderEngineModelBadge({ kind: "gemini", model: "team-plan:3:gemini-4-neon-latest-version", info: prefInfo });
  assert.equal(bLatestVer.modelName, "Gemini 4 Neon", bundleName + ": strips trailing latest-version without leaving Latest Version");
  assert.ok(!bLatestVer.text.includes("Latest Version"), bundleName + ": compact badge omits residual Latest Version");

  // 3c) Rule 3: monochrome SVG icons + effort suppression + raw engine/model hover title
  for (const [kind, wantEng] of [
    ["claude", "Claude"],
    ["codex", "Codex"],
    ["gemini", "Gemini"],
    ["opencode", "OpenCode"],
    ["unknown-plugin-engine", "Unknown-plugin-engine"],
  ]) {
    const b = T.renderEngineModelBadge({ kind, model: "gw:42:claude-opus-4-6-20250514", effort: "high" });
    assert.ok(b.html.includes("<svg ") && b.html.includes('aria-hidden="true"'), bundleName + ": " + kind + " renders decorative inline svg");
    assert.ok(b.html.includes('role="img"') && b.html.includes('title="' + wantEng + '"'), bundleName + ": " + kind + " .eng-ico exposes full engine name");
    assert.equal(b.modelName, "Opus 4.6");
    assert.equal(b.effortLabel, "高");
    assert.ok(b.tip.includes(wantEng) && b.tip.includes("gw:42:claude-opus-4-6-20250514"), bundleName + ": badge title preserves full engine & raw model ID: " + b.tip);
  }

  // Empty/default effort produces ZERO trailing middot or "default" noise
  const bNoEff = T.renderEngineModelBadge({ kind: "codex", model: "gpt-5.3-codex", effort: "default" });
  assert.equal(bNoEff.effortLabel, "");
  assert.ok(!bNoEff.html.includes("eng-sep") && !bNoEff.html.includes("eng-effort") && !bNoEff.html.toLowerCase().includes("default"), bundleName + ": default effort emits zero middot/default noise");
  assert.equal(bNoEff.text, "GPT-5.3 Codex");

  // Duplicate trailing effort in raw model ID never doubles up (no "Opus 4.6 High · 高")
  const bDedup = T.renderEngineModelBadge({ kind: "claude", model: "claude-opus-4-6-high", effort: "high" });
  assert.equal(bDedup.text, "Opus 4.6 · 高");
  assert.ok(!bDedup.text.includes("High"), bundleName + ": no duplicate High in badge text");
  I.setLang("en");
  const bDedupEn = T.renderEngineModelBadge({ kind: "claude", model: "claude-opus-4-6-high", effort: "high" });
  assert.equal(bDedupEn.text, "Opus 4.6 · High");
  I.setLang("zh");

  // ─── 4. Multi-topic aggregation priority (topicMatch > lastMentionAt > structured > totalCount>=3 > latestAt) ───
  T.setSup({
    router: { alive: true, kind: "claude", model: "gateway:7:claude-opus-4-6-20250514", effort: "high", status: "idle" },
    workers: [
      { name: "wk-multi", label: "多话题测试", topic: "多话题测试", kind: "claude", pane_id: "w1:p1", status: "working", cwd: "/home/dev/work/calico", model: "gateway:7:claude-opus-4-6-20250514", effort: "high", ended: false },
      { name: "wk-single", label: "单话题测试", kind: "codex", pane_id: "w2:p1", status: "working", cwd: "/home/dev/work/app", model: "gpt-5.3-codex", effort: "xhigh", ended: false },
      { name: "wk-zero", label: "零话题测试", kind: "gemini", pane_id: "w3:p1", status: "idle", cwd: "/home/dev/work/docs", model: "gemini-2.5-pro", effort: "", ended: false },
    ],
    entries: [
      // Topic 1 (older, but topicMatch = true via matching worker topic): MUST rank #1
      { id: "r-match", role: "user", topic: "多话题测试", text: "推进 多话题测试", at: "2026-12-01T08:00:00Z" },
      { id: "r-match-2", role: "calico", topic: "多话题测试", text: "已派 wk-multi 开始处理", at: "2026-12-01T08:05:00Z", re: { entry: "r-match", worker: "wk-multi", text: "推进 多话题测试" } },

      // Topic 2 (newer lastMentionAt than Topic 3, no topicMatch): MUST rank #2
      { id: "r-recent", role: "user", text: "重构缓存层", at: "2026-12-05T10:00:00Z" },
      { id: "r-recent-2", role: "calico", text: "wk-multi 刚汇报了缓存层基准结果", at: "2026-12-05T12:00:00Z", re: { entry: "r-recent", worker: "wk-multi", text: "重构缓存层" } },

      // Topic 3 (same lastMentionAt as Topic 4 & 5, structured = true & totalCount >= 3): MUST rank #3
      { id: "r-struct-big", role: "user", text: "修复构建脚本", at: "2026-12-04T09:00:00Z" },
      { id: "r-struct-big-2", role: "calico", text: "已派 wk-multi 修构建脚本", at: "2026-12-04T09:30:00Z", re: { entry: "r-struct-big", worker: "wk-multi", text: "修复构建脚本" } },
      { id: "r-struct-big-3", role: "user", text: "顺便检查 CI", at: "2026-12-04T09:31:00Z", re: { entry: "r-struct-big-2", text: "已派 wk-multi 修构建脚本" } },

      // Topic 4 (same lastMentionAt as Topic 3, structured = true, totalCount = 2 < 3): MUST rank #4
      { id: "r-struct-small", role: "user", text: "核对文档链接", at: "2026-12-04T09:10:00Z" },
      { id: "r-struct-small-2", role: "calico", text: "已派 wk-multi 核对链接", at: "2026-12-04T09:30:00Z", re: { entry: "r-struct-small", worker: "wk-multi", text: "核对文档链接" } },

      // Topic 5 (same lastMentionAt as Topic 3 & 4, unstructured plain mention only): MUST rank #5
      { id: "r-plain", role: "user", text: "顺便提一下 wk-multi 的日志格式", at: "2026-12-04T09:30:00Z" },
      { id: "r-plain-2", role: "calico", text: "收到，记下了", at: "2026-12-04T09:35:00Z", re: { entry: "r-plain", text: "日志格式" } },

      // Single-topic worker
      { id: "r-single", role: "user", text: "单话题需求评审", at: "2026-12-05T14:00:00Z" },
      { id: "r-single-2", role: "calico", text: "派给 wk-single", at: "2026-12-05T14:01:00Z", re: { entry: "r-single", worker: "wk-single", text: "单话题需求评审" } },
    ],
    topics: [
      { root_id: "r-match", latest_id: "r-match-2", topic: "多话题测试", total_count: 2, entry_ids: ["r-match", "r-match-2"], workers: ["wk-multi"],
        worker_links: { "wk-multi": { entry_id: "r-match-2", topic_match: true, owns: true } } },
      { root_id: "r-recent", latest_id: "r-recent-2", title: "重构缓存层", latest_at: "2026-12-05T12:00:00Z", total_count: 2, entry_ids: ["r-recent", "r-recent-2"], workers: ["wk-multi"] },
      { root_id: "r-struct-big", latest_id: "r-struct-big-3", title: "修复构建脚本", total_count: 3, entry_ids: ["r-struct-big", "r-struct-big-2", "r-struct-big-3"], workers: ["wk-multi"],
        worker_links: { "wk-multi": { entry_id: "r-struct-big-2", mention_at: "2026-12-04T09:30:00Z", structured: true } } },
      { root_id: "r-struct-small", latest_id: "r-struct-small-2", title: "核对文档链接", total_count: 2, entry_ids: ["r-struct-small", "r-struct-small-2"], workers: ["wk-multi"],
        worker_links: { "wk-multi": { entry_id: "r-struct-small-2", mention_at: "2026-12-04T09:30:00Z", structured: true } } },
      { root_id: "r-plain", latest_id: "r-plain-2", title: "日志格式", latest_at: "2026-12-04T09:35:00Z", total_count: 2, entry_ids: ["r-plain", "r-plain-2"], workers: ["wk-multi"],
        worker_links: { "wk-multi": { entry_id: "r-plain", mention_at: "2026-12-04T09:30:00Z" } } },
      { root_id: "r-single", latest_id: "r-single-2", title: "单话题需求评审", total_count: 2, entry_ids: ["r-single", "r-single-2"], workers: ["wk-single"] },
      { root_id: "r-archive", title: "早期架构讨论", workers: ["wk-multi"], latest_at: "2026-11-28T09:00:00Z", total_count: 5 },
    ],
  });
  T.setState({
    agents: [
      { pane_id: "w1:p1", name: "wk-multi", label: "多话题测试", kind: "claude", status: "working", is_agent: true, cwd: "/home/dev/work/calico", model: "gateway:7:claude-opus-4-6-20250514", effort: "high" },
      { pane_id: "w2:p1", name: "wk-single", label: "单话题测试", kind: "codex", status: "working", is_agent: true, cwd: "/home/dev/work/app", model: "gpt-5.3-codex", effort: "xhigh" },
      { pane_id: "w3:p1", name: "wk-zero", label: "零话题测试", kind: "gemini", status: "idle", is_agent: true, cwd: "/home/dev/work/docs", model: "gemini-2.5-pro" },
    ],
    machines: [],
  });

  const tMap = T.computeWorkerThreadMap();
  const multiInfo = tMap.get("wk-multi");
  assert.ok(multiInfo && Array.isArray(multiInfo.threads), bundleName + ": computeWorkerThreadMap returns threads list");
  assert.equal(multiInfo.rootId, "r-match", bundleName + ": primary rootId remains backward-compatible and honors topicMatch #1");
  assert.deepEqual(
    Array.from(multiInfo.threads.map((x) => x.rootId)),
    ["r-match", "r-recent", "r-struct-big", "r-struct-small", "r-plain", "r-archive"],
    bundleName + ": linked topics follow exact priority order (topicMatch > lastMentionAt > structured > totalCount>=3 > latestAt) from the server projection",
  );
  assert.equal(tMap.get("wk-single")?.threads?.length, 1, bundleName + ": single-topic worker collects 1 topic");
  assert.equal(tMap.has("wk-zero"), false, bundleName + ": zero-topic worker has no map entry");

  // ─── 5. Topbar linked topics (0 / 1 / 2+) + Popover keyboard & click + Slimmed More menu ───
  T.setView("calico");

  // 5a) 0 linked topics -> hidden, zero placeholder noise
  T.openWorkerDrawer({ worker: "wk-zero" });
  assert.equal(getEl("#wd-topic-btn").hidden, true, bundleName + ": 0 topics hides #wd-topic-btn");
  assert.equal(getEl("#wd-topic-btn").getAttribute("popovertarget"), null, bundleName + ": 0 topics removes popovertarget");

  // 5b) 1 linked topic -> direct jump on click, no count pill, no popovertarget
  T.openWorkerDrawer({ worker: "wk-single" });
  assert.equal(getEl("#wd-topic-btn").hidden, false, bundleName + ": 1 topic shows #wd-topic-btn");
  assert.equal(getEl("#wd-topic-label").textContent, "单话题需求评审");
  assert.equal(getEl("#wd-topic-count").hidden, true, bundleName + ": 1 topic hides +N count");
  assert.equal(getEl("#wd-topic-btn").getAttribute("popovertarget"), null, bundleName + ": 1 topic does not bind popovertarget");
  getEl("#wd-topic-btn").dispatch("click");
  assert.equal(T.getActiveThreadRoot(), "r-single", bundleName + ": clicking 1-topic button directly opens linked thread");
  assert.equal(T.getActiveWorkerKey(), null, bundleName + ": opening linked thread closes worker drawer");

  // 5c) 2+ linked topics -> primary title + "+5" count + popover list + keyboard nav + Esc closes popover only
  T.openWorkerDrawer({ worker: "wk-multi" });
  assert.equal(getEl("#wd-topic-btn").hidden, false);
  assert.equal(getEl("#wd-topic-count").hidden, false);
  assert.equal(getEl("#wd-topic-count").textContent, "+5", bundleName + ": 6 linked topics renders +5 suffix");
  assert.equal(getEl("#wd-topic-btn").getAttribute("popovertarget"), "wd-topic-menu");
  assert.equal(getEl("#wd-topic-btn").getAttribute("aria-controls"), "wd-topic-menu");
  assert.equal(getEl("#wd-topic-btn").getAttribute("aria-expanded"), "false");

  const popItems = getEl("#wd-topic-list").querySelectorAll(".wd-topic-item");
  assert.equal(popItems.length, 6, bundleName + ": popover lists all 6 linked topics");
  assert.ok(popItems[0].classList.contains("is-primary"), bundleName + ": primary topic marked is-primary");
  assert.equal(popItems[0].dataset.wdThreadRoot, "r-match");
  assert.equal(popItems[1].dataset.wdThreadRoot, "r-recent");

  // Open popover -> ArrowDown / ArrowUp / End / Home -> Escape closes popover ONLY (drawer stays open)
  getEl("#wd-topic-menu").showPopover();
  assert.equal(T.isWdTopicMenuOpen(), true);
  assert.equal(getEl("#wd-topic-btn").getAttribute("aria-expanded"), "true");
  popItems[0].focus();
  getEl("#wd-topic-menu").dispatch("keydown", { key: "ArrowDown" });
  assert.equal(getFocused(), popItems[1], bundleName + ": ArrowDown moves to 2nd topic item");
  getEl("#wd-topic-menu").dispatch("keydown", { key: "End" });
  assert.equal(getFocused(), popItems[5], bundleName + ": End jumps to last topic item");
  getEl("#wd-topic-menu").dispatch("keydown", { key: "Home" });
  assert.equal(getFocused(), popItems[0], bundleName + ": Home jumps to first topic item");
  getEl("#wd-topic-menu").dispatch("keydown", { key: "Escape" });
  assert.equal(T.isWdTopicMenuOpen(), false, bundleName + ": Escape closes #wd-topic-menu");
  assert.equal(T.getActiveWorkerKey(), "wk-multi", bundleName + ": Escape on popover keeps worker drawer open");
  assert.equal(getFocused(), getEl("#wd-topic-btn"), bundleName + ": Escape on popover restores focus to trigger");

  // Reopen and click 2nd item -> jumps directly to r-recent
  getEl("#wd-topic-menu").showPopover();
  getEl("#wd-topic-list").dispatch("click", { target: popItems[1] });
  assert.equal(T.isWdTopicMenuOpen(), false, bundleName + ": selecting topic closes popover");
  assert.equal(T.getActiveThreadRoot(), "r-recent", bundleName + ": selecting 2nd topic opens r-recent");

  // Reopen multi-topic worker and verify slimmed #wd-more-menu cwd copy
  T.openWorkerDrawer({ worker: "wk-multi" });
  assert.equal(getEl("#wd-mp-cwd").hidden, false, bundleName + ": slimmed More menu keeps copyable cwd");
  assert.equal(getEl("#wd-mp-cwd").dataset.cwd, "/home/dev/work/calico");
  getEl("#wd-mp-cwd").dispatch("click");
  assert.ok(copiedTexts.includes("/home/dev/work/calico"), bundleName + ": clicking #wd-mp-cwd copies raw cwd");

  // ─── 6. Site-wide consistency across Worker drawer, Sidebar, Detail, History, Topbar (#t32828) ───
  // 6a) Worker Drawer #wd-status
  const wdStatusHtml = getEl("#wd-status").innerHTML;
  assert.ok(wdStatusHtml.includes("eng-meta") && wdStatusHtml.includes("Opus 4.6") && wdStatusHtml.includes("高"), bundleName + ": #wd-status renders icon + Opus 4.6 · 高: " + wdStatusHtml);
  assert.ok(wdStatusHtml.includes("gateway:7:claude-opus-4-6-20250514"), bundleName + ": #wd-status tooltip keeps raw model ID");

  // 6b) Sidebar card itemSpec
  const spec = T.itemSpec({ pane_id: "w1:p1", name: "wk-multi", label: "多话题测试", kind: "claude", status: "working", is_agent: true, cwd: "/home/dev/work/calico", model: "gateway:7:claude-opus-4-6-20250514", effort: "high" }, null);
  assert.equal(spec.patch.glyphTitle, "Claude", bundleName + ": sidebar .glyph tooltip keeps full engine name");
  assert.ok(spec.html.includes('title="Claude"') && spec.html.includes("Opus 4.6") && spec.html.includes("高") && !spec.patch.subText.includes("gateway:7:"), bundleName + ": sidebar .sub renders friendly model + effort: " + spec.html);
  assert.ok(spec.patch.cardTitle.includes("gateway:7:claude-opus-4-6-20250514"), bundleName + ": sidebar card title preserves raw model ID");

  // 6d) Full-screen detail header (#d-kind / #d-model)
  T.setCurrent("w1:p1");
  T.renderHead();
  assert.equal(getEl("#d-model").hidden, false);
  assert.ok(getEl("#d-model").innerHTML.includes("eng-meta") && getEl("#d-model").innerHTML.includes("Opus 4.6") && getEl("#d-model").innerHTML.includes("高"), bundleName + ": #d-model renders unified badge");
  assert.equal(getEl("#d-kind").hidden, true, bundleName + ": #d-kind hides when #d-model already shows engine icon");

  // 6e) History header (#x-kind) and history list row (#recent-list)
  T.setHistory([{ id: "h1", name: "wk-past", kind: "codex", model: "org:1:gpt-5.3-codex-261118", effort: "xhigh", ended: "2026-12-05T10:00:00Z", cwd: "/tmp/p" }]);
  T.renderHistHead("h1");
  const xKindHtml = getEl("#x-kind").innerHTML;
  assert.ok(xKindHtml.includes("eng-meta") && xKindHtml.includes("GPT-5.3 Codex") && xKindHtml.includes("很高") && xKindHtml.includes('title="Codex"'), bundleName + ": #x-kind renders unified badge for history record: " + xKindHtml);
  T.renderSessions();
  const recentHtml = getEl("#recent-list").innerHTML;
  assert.ok(recentHtml.includes("GPT-5.3 Codex") && recentHtml.includes("很高") && recentHtml.includes('title="Codex"'), bundleName + ": #recent-list renders friendly model + effort + engine tooltip: " + recentHtml);

  // 6f) Topbar model switcher renderCalicoHead
  T.renderCalicoHead();
  assert.equal(getEl("#calico-head-model").textContent, "Opus 4.6", bundleName + ": topbar #calico-head-model uses unified friendlyModelDisplay");
  assert.equal(getEl("#calico-head-model").title, "gateway:7:claude-opus-4-6-20250514", bundleName + ": topbar preserves raw model ID in hover title");
  assert.equal(getEl("#calico-head-effort").textContent, "· 高", bundleName + ": topbar renders localized effort");
  assert.equal(getEl("#calico-head-eng").title, "Claude", bundleName + ": topbar engine icon exposes full engine name");

  // 6g) Cold-start -> catalog-loaded regression: ugly plugin catalog label/display_name must NOT overwrite cold-start beautified name
  T.setPlugin({ id: "plug-edge", label: "Edge Plugin", icon: "spark" });
  T.setSup({
    router: { alive: true, kind: "plug-edge", model: "gateway:42:gemini-4-neon-261118", effort: "high", status: "idle" },
    workers: [],
    entries: [],
    topics: [],
  });
  T.renderCalicoHead();
  assert.equal(getEl("#calico-head-model").textContent, "Gemini 4 Neon", bundleName + ": cold-start topbar beautifies raw model ID");
  assert.equal(getEl("#calico-head-model").title, "gateway:42:gemini-4-neon-261118", bundleName + ": cold-start topbar title keeps raw ID");
  T.setModels("plug-edge", {
    default: "gateway:42:gemini-4-neon-261118",
    models: [{ id: "gateway:42:gemini-4-neon-261118", display_name: "gemini-4-neon 261118" }],
  });
  T.renderCalicoHead();
  assert.equal(getEl("#calico-head-model").textContent, "Gemini 4 Neon", bundleName + ": loaded catalog raw display_name must not overwrite beautified cold-start name");
  assert.equal(getEl("#calico-head-model").title, "gateway:42:gemini-4-neon-261118", bundleName + ": loaded catalog still preserves raw ID in hover title");
  const bAfterCat = T.renderEngineModelBadge({ kind: "plug-edge", model: "gateway:42:gemini-4-neon-261118", effort: "high" });
  assert.equal(bAfterCat.modelName, "Gemini 4 Neon", bundleName + ": badge cleans loaded catalog display_name");
  assert.ok(bAfterCat.tip.includes("gateway:42:gemini-4-neon-261118") && bAfterCat.html.includes('title="' + bAfterCat.tip + '"'), bundleName + ": badge after catalog load preserves engine, full model, and raw ID in hover title");
}

console.log("worker drawer UX & friendly model mapping contracts ok (web)");
`
	out, err := runTopicNodeScript(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("worker drawer UX upgrade test failed: %v\n%s", err, string(out))
	}
	t.Logf("%s", strings.TrimSpace(string(out)))
}
