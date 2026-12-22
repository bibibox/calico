package web

import (
	"os"
	"strings"
	"testing"
)

func TestCodexWebQuestionFreeformAndBlockedFallback(t *testing.T) {
	t.Parallel()

	cssSrc := string(AppCSS())

	i18nBytes, err := os.ReadFile("i18n.js")
	if err != nil {
		t.Fatalf("read web/i18n.js: %v", err)
	}
	i18nJS := string(i18nBytes)

	// 1. Bilingual i18n parity check (each key once in D.zh and once in D.en).
	for _, key := range []string{
		"calico.askAnswerPlaceholder",
		"calico.askNotesPlaceholder",
		"calico.askSend",
		"detail.blockedTermErr",
	} {
		if n := strings.Count(i18nJS, `"`+key+`":`); n != 2 {
			t.Errorf("i18n key %s must appear once in D.zh and once in D.en, got %d", key, n)
		}
	}

	// 2. Frameless minimal CSS contracts.
	for _, pair := range []struct {
		name string
		src  string
	}{
		{"web/app.css", cssSrc},
	} {
		for _, want := range []string{
			".ask-freeform {",
			".ask-freeform-input {",
			"border: 0;",
			".ask-freeform-send {",
			".toast-act {",
		} {
			if !strings.Contains(pair.src, want) {
				t.Errorf("%s missing expected CSS rule %q", pair.name, want)
			}
		}
	}

	// 3. Runtime Node VM contracts against web/app.js.
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const bundle = require("../scripts/web-bundle.cjs");

const rootDir = path.resolve("..");
const webAppSrc = bundle.readWebAppJS(rootDir);
const i18nSrc = fs.readFileSync("i18n.js", "utf8");

function runSuite(label, appSrc) {
  const marker = "boot();";
  const bootIdx = appSrc.lastIndexOf(marker);
  assert.ok(bootIdx > 0, label + ": boot() marker found");
  const instrumented = appSrc.slice(0, bootIdx) +
    "\n  globalThis.__codexAskTest = {\n" +
    "    askHTML,\n" +
    "    patchAskCardInPlace,\n" +
    "    submitAskFreeform,\n" +
    "    renderTurnAsk,\n" +
    "    hasRenderedAskCard,\n" +
    "    makeBlockedSendError,\n" +
    "    sendMessageToPane,\n" +
    "    toast,\n" +
    "    setState: (next) => { state = next; },\n" +
    "    setCurrent: (id) => { current = id; },\n" +
    "    setModeState: (m) => { mode = m; detailPeekMode = m === 'screen' ? 'screen' : ''; },\n" +
    "    getModeState: () => ({ mode, detailPeekMode }),\n" +
    "    setWdState: (pane, m) => { wdPaneId = pane; wdMode = m; wdPeekMode = m === 'screen' ? 'screen' : ''; },\n" +
    "    getWdModeState: () => ({ wdMode, wdPeekMode }),\n" +
    "  };\n})();";

  function makeClassList(el) {
    const set = new Set();
    return {
      _set: set,
      add: (...cs) => { cs.forEach((c) => c && set.add(c)); el._className = [...set].join(" "); },
      remove: (...cs) => { cs.forEach((c) => set.delete(c)); el._className = [...set].join(" "); },
      toggle: (c, f) => {
        const on = f === undefined ? !set.has(c) : !!f;
        if (on) set.add(c); else set.delete(c);
        el._className = [...set].join(" ");
        return on;
      },
      contains: (c) => set.has(c),
    };
  }

  function makeEl(id = "", tag = "DIV") {
    const listeners = new Map();
    const attrs = new Map();
    const el = {
      id,
      tagName: tag.toUpperCase(),
      hidden: false,
      disabled: false,
      value: "",
      _className: "",
      get className() { return el._className; },
      set className(v) {
        el._className = String(v || "");
        el.classList._set.clear();
        for (const c of el._className.split(/\s+/).filter(Boolean)) el.classList._set.add(c);
      },
      textContent: "",
      _innerHTML: "",
      dataset: {},
      style: {},
      children: [],
      parentNode: null,
      focused: false,
      focus() { el.focused = true; },
      setAttribute(k, v) {
        attrs.set(k, String(v));
        if (k.startsWith("data-")) el.dataset[k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase())] = String(v);
        if (k === "class") {
          el.className = String(v);
          String(v).split(/\s+/).filter(Boolean).forEach((c) => el.classList.add(c));
        }
      },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      hasAttribute(k) { return attrs.has(k); },
      addEventListener(ev, fn) {
        if (!listeners.has(ev)) listeners.set(ev, []);
        listeners.get(ev).push(fn);
      },
      dispatch(ev, evt = {}) {
        for (const fn of listeners.get(ev) || []) fn(evt);
      },
      append(...nodes) {
        for (const n of nodes) {
          if (!n || typeof n !== "object") continue;
          n.parentNode = el;
          el.children.push(n);
        }
      },
      appendChild(n) { el.append(n); return n; },
      insertBefore(n, ref) {
        if (!n) return n;
        n.parentNode = el;
        const idx = ref ? el.children.indexOf(ref) : -1;
        if (idx >= 0) el.children.splice(idx, 0, n);
        else el.children.push(n);
        return n;
      },
      removeChild(n) {
        const idx = el.children.indexOf(n);
        if (idx >= 0) el.children.splice(idx, 1);
        if (n) n.parentNode = null;
        return n;
      },
      remove() {
        if (el.parentNode) el.parentNode.removeChild(el);
      },
      cloneNode() {
        const c = makeEl("", el.tagName);
        String(el.className || "").split(/\s+/).filter(Boolean).forEach((cls) => c.classList.add(cls));
        c.textContent = el.textContent;
        c._innerHTML = el._innerHTML;
        for (const [k, v] of attrs) c.setAttribute(k, v);
        for (const ch of el.children) c.appendChild(ch.cloneNode(true));
        return c;
      },
      matches(sel) {
        if (sel.startsWith(".")) return el.classList.contains(sel.slice(1));
        if (sel.startsWith("#")) return el.id === sel.slice(1);
        return el.tagName.toLowerCase() === sel.toLowerCase();
      },
      closest(sel) {
        let cur = el;
        while (cur) {
          if (cur.matches?.(sel)) return cur;
          cur = cur.parentNode;
        }
        return null;
      },
      querySelector(sel) {
        if (!sel || sel === "dialog[open]") return null;
        for (const ch of el.children) {
          if (ch.matches?.(sel)) return ch;
          const found = ch.querySelector?.(sel);
          if (found) return found;
        }
        if (sel.startsWith("#")) return getEl(sel);
        return null;
      },
      querySelectorAll(sel) {
        const out = [];
        for (const ch of el.children) {
          if (ch.matches?.(sel)) out.push(ch);
          if (ch.querySelectorAll) out.push(...ch.querySelectorAll(sel));
        }
        return out;
      },
      get firstElementChild() { return el.children[0] || null; },
      get nextSibling() {
        if (!el.parentNode) return null;
        const i = el.parentNode.children.indexOf(el);
        return i >= 0 ? (el.parentNode.children[i + 1] || null) : null;
      },
      get innerHTML() { return el._innerHTML; },
      set innerHTML(v) { el._innerHTML = String(v ?? ""); },
    };
    el.classList = makeClassList(el);
    return el;
  }

  const byId = new Map();
  const getEl = (id) => {
    const key = String(id || "").replace(/^#/, "");
    if (!byId.has(key)) byId.set(key, makeEl(key));
    return byId.get(key);
  };
  for (const id of ["live", "wd-live", "worker-drawer", "toasts", "viewer", "detail", "mode-seg", "composer", "input", "thread", "keys", "kbd-toggle", "super-thread"]) {
    getEl(id);
  }
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
    const f = getEl(formSel);
    const origQs = f.querySelector;
    f.querySelector = (s) => {
      if (s === "textarea") return getEl(inputSel);
      if (s === ".send" || s === ".files" || s === ".attach" || s === 'input[type="file"]') return getEl(formSel + " " + s);
      return origQs(s);
    };
  }
  getEl("worker-drawer").hidden = true;
  getEl("live").hidden = true;
  getEl("wd-live").hidden = true;

  const fetchCalls = [];
  let promptShouldBlock = false;
  let askAnswerState = "";
  let holdAnswers = false;
  const answerHolds = [];
  const mockFetch = async (url, init = {}) => {
    const body = init.body ? JSON.parse(init.body) : null;
    fetchCalls.push({ url: String(url), method: init.method || "GET", body });
    if (holdAnswers && String(url).includes("/api/super/ask/answer")) await new Promise((r) => answerHolds.push(r));
    if (String(url).includes("/api/super/ask/answer") && askAnswerState) {
      return {
        ok: false,
        status: 409,
        text: async () => JSON.stringify({ error: "ask settled", state: askAnswerState }),
      };
    }
    if (String(url).includes("/prompt") && promptShouldBlock) {
      return {
        ok: false,
        status: 409,
        text: async () => JSON.stringify({ error: "agent is blocked" }),
      };
    }
    return {
      ok: true,
      status: 200,
      text: async () => JSON.stringify({ ok: true }),
    };
  };

  const doc = {
    documentElement: makeEl("html", "HTML"),
    body: makeEl("body", "BODY"),
    head: makeEl("head", "HEAD"),
    hidden: false,
    activeElement: null,
    hasFocus: () => true,
    createElement: (tag) => makeEl("", tag),
    createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    getElementById: (id) => getEl(id),
    addEventListener: () => {},
    removeEventListener: () => {},
  };

  const ls = new Map();
  const sandbox = {
    window: null,
    self: null,
    globalThis: null,
    document: doc,
    console,
    fetch: mockFetch,
    URL,
    URLSearchParams,
    addEventListener: () => {},
    removeEventListener: () => {},
    dispatchEvent: () => true,
    HTMLDialogElement: { prototype: {} },
    visualViewport: { height: 900, width: 1440, offsetTop: 0, scale: 1, addEventListener() {} },
    innerWidth: 1440,
    innerHeight: 900,
    devicePixelRatio: 1,
    CSS: { supports: () => false, escape: (s) => String(s) },
    AbortController,
    performance: { now: () => Date.now() },
    setTimeout: (fn) => { return 1; },
    clearTimeout: () => {},
    setInterval: () => 1,
    clearInterval: () => {},
    requestAnimationFrame: (fn) => { fn(); return 1; },
    cancelAnimationFrame: () => {},
    queueMicrotask: (fn) => Promise.resolve().then(fn),
    location: { hash: "", pathname: "/", search: "", origin: "http://127.0.0.1:0", href: "http://127.0.0.1:0/" },
    history: { replaceState: () => {}, pushState: () => {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    localStorage: {
      getItem: (k) => (ls.has(k) ? ls.get(k) : null),
      setItem: (k, v) => ls.set(k, String(v)),
      removeItem: (k) => ls.delete(k),
    },
    sessionStorage: { getItem: () => null, setItem: () => {}, removeItem: () => {} },
    matchMedia: () => ({ matches: false, addEventListener: () => {}, removeEventListener: () => {} }),
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    EventSource: class { close() {} addEventListener() {} },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    Event: class { constructor(t) { this.type = t; } },
    DOMParser: undefined,
    getComputedStyle: () => ({}),
  };
  sandbox.window = sandbox;
  sandbox.self = sandbox;
  sandbox.globalThis = sandbox;

  vm.runInNewContext(i18nSrc, sandbox);
  sandbox.CalicoI18n.setLang("zh");
  vm.runInNewContext(instrumented, sandbox);

  const T = sandbox.__codexAskTest;
  assert.ok(T, label + ": missing __codexAskTest export");

  // A. askHTML renders frameless freeform input for pure freeform & choices+freeform, and omits it for plain choices.
  const pureFreeformHTML = T.askHTML({
    question: "Question 1/1\nWhich skill path is wrong?",
    freeform: true,
    choices: [],
    hint: "enter to submit answer · esc to interrupt",
  }, "codex");
  assert.ok(pureFreeformHTML.includes('class="ask-freeform"'), label + ": pure freeform must render .ask-freeform");
  assert.ok(pureFreeformHTML.includes("输入你的回答…"), label + ": pure freeform uses answer placeholder");
  assert.ok(!pureFreeformHTML.includes('data-k="up"'), label + ": pure freeform must not clutter card with arrow keys");

  const notesFreeformHTML = T.askHTML({
    question: "Which files should we patch?",
    freeform: true,
    choices: [{ text: "1", label: "Core", current: true }, { text: "2", label: "All" }],
  }, "codex");
  assert.ok(notesFreeformHTML.includes('class="choices"'), label + ": choices+freeform keeps choice buttons");
  assert.ok(notesFreeformHTML.includes('class="ask-freeform"'), label + ": choices+freeform includes freeform input");
  assert.ok(notesFreeformHTML.includes("补充说明或自定义回复…"), label + ": choices+freeform uses notes placeholder");

  const plainChoicesHTML = T.askHTML({
    question: "Allow bash command?",
    choices: [{ text: "1", label: "Yes", current: true }, { text: "2", label: "No" }],
  }, "claude");
  assert.ok(!plainChoicesHTML.includes('class="ask-freeform"'), label + ": ordinary choice card must not render .ask-freeform");

  // B. patchAskCardInPlace preserves .ask-freeform-input DOM node and typed draft across live polls.
  function buildAskNode(withFreeform, ph) {
    const ask = makeEl("", "DIV");
    ask.classList.add("ask");
    const qBox = makeEl("", "DIV"); qBox.classList.add("ask-q");
    const qEl = makeEl("", "DIV"); qEl.classList.add("q"); qEl.textContent = "Question?";
    qBox.appendChild(qEl);
    ask.appendChild(qBox);
    if (withFreeform) {
      const form = makeEl("", "FORM"); form.classList.add("ask-freeform");
      const inp = makeEl("", "INPUT"); inp.classList.add("ask-freeform-input");
      inp.setAttribute("placeholder", ph);
      inp.setAttribute("aria-label", ph);
      const btn = makeEl("", "BUTTON"); btn.classList.add("ask-freeform-send"); btn.textContent = "发送";
      form.append(inp, btn);
      ask.appendChild(form);
    }
    const keys = makeEl("", "DIV"); keys.classList.add("ask-keys");
    ask.appendChild(keys);
    return ask;
  }
  const curAsk = buildAskNode(true, "输入你的回答…");
  const origInput = curAsk.querySelector(".ask-freeform-input");
  origInput.value = "check tools/schema.json";
  const nextAskSame = buildAskNode(true, "输入你的回答…");
  T.patchAskCardInPlace(curAsk, nextAskSame);
  assert.equal(curAsk.querySelector(".ask-freeform-input"), origInput, label + ": live poll must preserve input node");
  assert.equal(origInput.value, "check tools/schema.json", label + ": live poll must preserve typed draft");
  T.patchAskCardInPlace(curAsk, buildAskNode(false, ""));
  assert.equal(curAsk.querySelector(".ask-freeform"), null, label + ": toggling freeform off removes .ask-freeform");
  T.patchAskCardInPlace(curAsk, buildAskNode(true, "补充说明或自定义回复…"));
  assert.ok(curAsk.querySelector(".ask-freeform"), label + ": toggling freeform on inserts .ask-freeform");

  // C. submitAskFreeform answers through the Hub with the card's dialog id and showing, like a choice.
  T.setState({ agents: [{ pane_id: "w1:p2", is_agent: true, status: "blocked", actions: { send: "prompt", terminal: true, read: true, approve: true } }], shells: [], machines: [] });
  const subAsk = buildAskNode(true, "输入你的回答…");
  subAsk.dataset.askId = "q7";
  subAsk.dataset.askInteraction = "it7";
  const subForm = subAsk.querySelector(".ask-freeform");
  const subInp = subAsk.querySelector(".ask-freeform-input");
  const subBtn = subAsk.querySelector(".ask-freeform-send");
  const cmd = { hub: null, target: { pane_id: "w1:p2" } };
  subInp.value = "  fix skill paths too  ";
  fetchCalls.length = 0;
  return Promise.resolve(T.submitAskFreeform(subForm, "w1:p2", getEl("live"), cmd, true)).then(async () => {
    assert.equal(fetchCalls.length, 1, label + ": expected 1 POST /api/super/ask/answer call");
    assert.equal(fetchCalls[0].url, "/api/super/ask/answer", label + ": freeform answers through the Hub, never a bare pane text write");
    assert.deepEqual(fetchCalls[0].body, { pane: "w1:p2", id: "q7", interaction: "it7", text: "fix skill paths too" },
      label + ": names the dialog and its showing, with the trimmed text");
    assert.equal(subInp.value, "", label + ": clears input on success");

    // C2. A settled showing refuses the answer: the text, the input and the card come back for another look.
    delete subAsk.dataset.busy;
    subAsk.style.opacity = "";
    subInp.disabled = false;
    subBtn.disabled = false;
    subInp.value = "late answer";
    askAnswerState = "answered";
    fetchCalls.length = 0;
    await T.submitAskFreeform(subForm, "w1:p2", getEl("live"), cmd, true);
    askAnswerState = "";
    assert.equal(fetchCalls.length, 1, label + ": a refused answer is not retried");
    assert.equal(subInp.value, "late answer", label + ": a refused answer keeps the typed text");
    assert.equal(subInp.disabled, false, label + ": a refused answer re-enables the input");
    assert.equal(subBtn.disabled, false, label + ": a refused answer re-enables send");
    assert.equal(subAsk.dataset.busy, undefined, label + ": a refused answer frees the card");

    // C3. A view that does not answer dialogs sends nothing and keeps the text.
    fetchCalls.length = 0;
    await T.submitAskFreeform(subForm, "w1:p2", getEl("live"), cmd, false);
    assert.equal(fetchCalls.length, 0, label + ": a read-only view sends no answer");
    assert.equal(subInp.value, "late answer", label + ": a read-only view keeps the typed text");

    // C4. An older node's card (no dialog id) types the answer into its pane through the session command.
    delete subAsk.dataset.askId;
    delete subAsk.dataset.askInteraction;
    fetchCalls.length = 0;
    await T.submitAskFreeform(subForm, "w1:p2", getEl("live"), cmd, true);
    assert.equal(fetchCalls.length, 1, label + ": older node card sends once");
    assert.equal(fetchCalls[0].url, "/api/session/text", label + ": older node card types through the session command");
    assert.deepEqual(fetchCalls[0].body, { target: { pane_id: "w1:p2" }, input: { text: "late answer", enter: true } },
      label + ": older node card types the text and Enter");

    // C5. Whitespace-only answers never send.
    delete subAsk.dataset.busy;
    subInp.disabled = false;
    subInp.value = "   ";
    fetchCalls.length = 0;
    await T.submitAskFreeform(subForm, "w1:p2", getEl("live"), cmd, true);
    assert.equal(fetchCalls.length, 0, label + ": empty answer is not sent");

    // C6. The card moves to another showing while an answer is in flight: the new one gets a clean input,
    // and the old reply can neither free nor clear it.
    const mvAsk = buildAskNode(true, "输入你的回答…");
    mvAsk.setAttribute("data-ask-id", "q7");
    mvAsk.setAttribute("data-ask-interaction", "it7");
    const oldInp = mvAsk.querySelector(".ask-freeform-input");
    oldInp.value = "old answer";
    holdAnswers = true;
    fetchCalls.length = 0;
    const oldSent = T.submitAskFreeform(mvAsk.querySelector(".ask-freeform"), "w1:p2", getEl("live"), cmd, true);
    const nextShowing = buildAskNode(true, "输入你的回答…");
    nextShowing.setAttribute("data-ask-id", "q7");
    nextShowing.setAttribute("data-ask-interaction", "it8");
    T.patchAskCardInPlace(mvAsk, nextShowing);
    const newInp = mvAsk.querySelector(".ask-freeform-input");
    assert.notEqual(newInp, oldInp, label + ": a new showing replaces the input");
    assert.deepEqual([newInp.value, newInp.disabled, mvAsk.dataset.busy], ["", false, undefined],
      label + ": a new showing starts with no draft, enabled and not busy");
    newInp.value = "new answer";
    const newSent = T.submitAskFreeform(mvAsk.querySelector(".ask-freeform"), "w1:p2", getEl("live"), cmd, true);
    await new Promise((r) => setImmediate(r));
    assert.equal(answerHolds.length, 2, label + ": both answers are in flight");
    assert.equal(fetchCalls[1].body.interaction, "it8", label + ": the new answer names the new showing");
    askAnswerState = "answered";
    answerHolds[0]();
    await oldSent;
    askAnswerState = "";
    assert.deepEqual([mvAsk.dataset.busy, newInp.disabled, newInp.value], ["1", true, "new answer"],
      label + ": the old refused reply leaves the new answer pending");
    holdAnswers = false;
    answerHolds[1]();
    await newSent;
    assert.equal(newInp.value, "", label + ": the new reply still clears its input");

    // D. Blocked send error differentiates rendered .ask card vs no-card terminal wait.
    T.setState({ agents: [{ pane_id: "w1:p2", is_agent: true, status: "blocked", actions: { send: "prompt", terminal: true, read: true } }], shells: [], machines: [] });
    T.setCurrent("w1:p2");
    T.setModeState("chat");
    promptShouldBlock = true;

    // D1: No rendered .ask card -> explicit terminal wait message + clickable "查看终端" action.
    const liveBox = getEl("live");
    liveBox.hidden = true;
    liveBox.children.length = 0;
    liveBox.innerHTML = "";
    assert.equal(T.hasRenderedAskCard("detail"), false, label + ": hidden live box has no ask card");
    let caughtNoCard = null;
    try {
      await T.sendMessageToPane("w1:p2", "continue");
    } catch (e) {
      caughtNoCard = e;
    }
    assert.ok(caughtNoCard, label + ": blocked send must throw");
    assert.equal(caughtNoCard.message, "agent 正在终端等待交互，请先在终端处理", label + ": no-card blocked copy must not reference missing card");
    assert.ok(caughtNoCard.toastOpts?.action?.label === "查看终端", label + ": no-card blocked toast offers terminal jump action");

    // Verify toast renders the action button and clicking it switches detail view to screen mode.
    const toastsEl = getEl("toasts");
    toastsEl.children.length = 0;
    T.toast(caughtNoCard.message, "attn", caughtNoCard.toastOpts);
    const actBtn = toastsEl.querySelector(".toast-act");
    assert.ok(actBtn && actBtn.textContent === "查看终端", label + ": toast renders .toast-act button");
    actBtn.dispatch("click", {});
    assert.equal(T.getModeState().detailPeekMode, "screen", label + ": clicking toast action switches detail view to terminal screen");

    // D2: Rendered .ask card present -> preserves original card-above message with no redundant terminal button.
    T.setModeState("chat");
    liveBox.hidden = false;
    liveBox.children.length = 0;
    liveBox.appendChild(buildAskNode(false, ""));
    assert.equal(T.hasRenderedAskCard("detail"), true, label + ": visible live box with .ask detected");
    let caughtWithCard = null;
    try {
      await T.sendMessageToPane("w1:p2", "continue");
    } catch (e) {
      caughtWithCard = e;
    }
    assert.equal(caughtWithCard.message, "agent 正在等你确认，先处理上面的确认卡片", label + ": rendered card keeps original blocked message");
    assert.equal(caughtWithCard.toastOpts, undefined, label + ": rendered card does not attach terminal-jump toast action");

    // D3: Worker drawer scope without .ask card switches worker drawer to screen mode.
    const wdDrawer = getEl("worker-drawer");
    const wdLive = getEl("wd-live");
    wdDrawer.hidden = false;
    wdLive.hidden = true;
    wdLive.children.length = 0;
    T.setWdState("w1:p2", "chat");
    let caughtWd = null;
    try {
      await T.sendMessageToPane("w1:p2", "go");
    } catch (e) {
      caughtWd = e;
    }
    assert.equal(caughtWd.message, "agent 正在终端等待交互，请先在终端处理", label + ": worker drawer no-card blocked copy");
    assert.equal(caughtWd.toastOpts?.action?.label, "查看终端", label + ": worker drawer offers terminal jump action");
    caughtWd.toastOpts.action.run();
    assert.equal(T.getWdModeState().wdPeekMode, "screen", label + ": clicking worker drawer toast action switches drawer to screen");

    // E. renderTurnAsk closes async Codex ask once a later user message exists, and stays open before that.
    const openAsyncHtml = T.renderTurnAsk(
      { kind: "ask", name: "request_user_input_async", text: "Pick path?", options: ["a", "b"], output: "" },
      [{ kind: "ask", name: "request_user_input_async", text: "Pick path?" }],
      0,
      { id: "thread" }
    );
    assert.ok(openAsyncHtml.includes('class="ask-card open"'), label + ": unanswered async Codex ask stays open");
    const closedAsyncHtml = T.renderTurnAsk(
      { kind: "ask", name: "request_user_input_async", text: "Pick path?", options: ["a", "b"], output: "" },
      [{ kind: "ask", name: "request_user_input_async", text: "Pick path?" }, { kind: "user", text: "a" }],
      0,
      { id: "thread" }
    );
    assert.ok(!closedAsyncHtml.includes('class="ask-card open"'), label + ": async Codex ask closes once user replies later");

    // F. English i18n parity.
    sandbox.CalicoI18n.setLang("en");
    const enFreeform = T.askHTML({ question: "Need details?", freeform: true, choices: [] }, "codex");
    assert.ok(enFreeform.includes("Type your answer…") && enFreeform.includes(">Send<"), label + ": en freeform copy");
    const enErr = T.makeBlockedSendError("detail", "w1:p2");
    liveBox.hidden = true;
    const enNoCardErr = T.makeBlockedSendError("detail", "w1:p2");
    assert.ok(enErr.message.includes("handle the prompt card above first"), label + ": en card-present blocked copy");
    assert.ok(enNoCardErr.message.includes("handle it in the terminal first"), label + ": en no-card blocked copy");
    assert.equal(enNoCardErr.toastOpts?.action?.label, "View terminal", label + ": en terminal jump action");
  });
}

(async () => {
  await runSuite("web/app.js", webAppSrc);
  console.log("CODEX_WEB_QUESTION_OK");
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("Node VM contract test failed: %v\n%s", err, string(out))
	} else if !strings.Contains(string(out), "CODEX_WEB_QUESTION_OK") {
		t.Fatalf("unexpected Node VM output: %s", string(out))
	}
}
