"use strict";

const assert = require("node:assert/strict");
const { getEventListeners } = require("node:events");
const fs = require("node:fs");
const vm = require("node:vm");
const path = require("node:path");

class Element extends EventTarget {
  children = [];
  style = {};
  dataset = {};
  isConnected = true;
  get childElementCount() { return this.children.length; }
  get lastElementChild() { return this.children.at(-1); }
  get offsetWidth() { return Math.min(372, parseFloat(this.style.maxWidth)); }
  get offsetHeight() { return Math.min(200, parseFloat(this.style.maxHeight)); }
  contains(child) { return child === this || this.children.some(c => c.contains(child)); }
  closest(selector) { return selector === "." + this.className ? this : this.parentElement?.closest(selector); }
  matches(selector) { return selector === ":hover" && this.hovered; }
  set innerHTML(_) { assert.fail("plugin data must never be parsed as HTML"); }
  getAttribute(key) { return this[key] ?? null; }
  setAttribute(key, value) { this[key] = value; }
  removeAttribute(key) { delete this[key]; }
  appendChild(child) { this.insertBefore(child, null); }
  insertBefore(child, ref) {
    child.parentElement = this;
    this.children.splice(ref ? this.children.indexOf(ref) : this.children.length, 0, child);
  }
  replaceChildren(fragment) { this.children = fragment.children; }
  remove() {
    this.isConnected = false;
    this.parentElement.children.splice(this.parentElement.children.indexOf(this), 1);
  }
  getBoundingClientRect() {
    if (this.rect) return this.rect;
    return this.className === "ma-button" ? { left: 60, right: 84, top: 250, bottom: 275 }
      : { left: 0, right: 390, top: 0, bottom: 700 };
  }
  focus() { document.activeElement = this; }
}

const viewer = new Element(), box = new Element();
viewer.appendChild(box);
function makeRow(id) {
  const row = new Element(), bar = new Element(), time = new Element(), copy = new Element();
  box.appendChild(row);
  row.appendChild(bar);
  row.dataset.threadRoot = "e1";
  row.matches = sel => sel.includes(".say");
  row.querySelector = () => bar;
  copy.dataset.copy = id;
  bar.appendChild(copy);
  bar.appendChild(time);
  bar.querySelector = sel => sel === ".t" ? time : sel === ".ma-slot"
    ? bar.children.find(c => c.className === "ma-slot") : copy;
  bar.querySelectorAll = () => bar.querySelector(".ma-slot")?.children || [];
  return bar;
}
const first = makeRow("e1"), second = makeRow("e2");
box.querySelectorAll = selector => selector ? [first, second].map(bar => bar.querySelector(".ma-slot")).filter(Boolean)
  : first.querySelectorAll().concat(second.querySelectorAll());
const body = new Element(), window = new EventTarget(), document = new EventTarget();
Object.assign(document, { body, createElement: () => new Element(), createDocumentFragment: () => new Element() });
Object.assign(window, { innerWidth: 390, innerHeight: 700 });
const requests = [], observed = [], timers = new Set();
let intersect, lang = "en", reply, resume, now = 0, pluginFetches = 0;
const tick = () => new Promise(resolve => setImmediate(resolve));
async function advance(ms) {
  const end = now + ms;
  for (;;) {
    const next = [...timers].sort((a, b) => a.at - b.at)[0];
    if (!next || next.at > end) break;
    now = next.at;
    timers.delete(next);
    next.fn();
    await tick();
  }
  now = end;
}
const context = {
  window, document, AbortController, URLSearchParams, TextDecoder,
  Date: { now: () => now },
  setTimeout(fn, delay) {
    const timer = { fn, at: now + delay };
    timers.add(timer);
    return timer;
  },
  clearTimeout: timer => timers.delete(timer),
  view: "calico", viewScroller: () => viewer, $: sel => sel === "#super-thread" ? box : null, curLang: () => lang,
  fetchAutoPlugins: () => { pluginFetches++; },
  tx: key => key, guardPopoverClosePin() {},
  parseSuperNode: svg => Object.assign(new Element(), { svg }),
  IntersectionObserver: class {
    constructor(cb) { intersect = cb; }
    observe(b) { observed.push({ target: b, isIntersecting: true }); }
    unobserve() {}
    disconnect() { observed.length = 0; }
  },
  fetch: async (url, init) => {
    requests.push({ url, init });
    if (reply === "pending") await new Promise(resolve => { resume = resolve; });
    if (reply === "error") throw Error("offline");
    return Response.json(reply);
  },
};
const intIconsMatch = fs.readFileSync(path.join(__dirname, "../js/07a-automation.js"), "utf8").match(/const INT_ICONS = \{[\s\S]*?\n  \};/);
const src = [intIconsMatch ? intIconsMatch[0] : "const INT_ICONS = {};", 'const pluginGlyphKey = () => "plugin", GLYPHS = {};',
  ...["05d-message-actions.js", "07c-local-plugins.js"]
    .map(file => fs.readFileSync(path.join(__dirname, "../js", file), "utf8"))].join("\n");
const actions = vm.runInNewContext(src + "\nmessageActions", context);
const inspect = { id: "inspect", title: "Inspect", title_zh: "Localized", icon: "chat", scope: "topic",
  summary: true, path: "/checks" };
const plugin = { id: "demo", web_proxy_url: "/plugins/demo/", enabled: true, state: "connected", message_actions: [inspect] };
const other = { ...plugin, id: "other", web_proxy_url: "/plugins/other/", message_actions: [
  { id: "inspect", title: "Message", scope: "message", path: "/read" },
] };
const click = b => {
  document.dispatchEvent(Object.defineProperty(new Event("pointerdown"), "target", { value: b }));
  b.onclick({ stopPropagation() {} });
};
const esc = () => window.dispatchEvent(Object.assign(new Event("keydown"), { key: "Escape" }));
const scroll = target => window.dispatchEvent(Object.defineProperty(new Event("scroll"), "target", { value: target }));
const dwell = 280;
function enter(el, pointerType = "mouse") {
  el.hovered = pointerType === "mouse";
  el.dispatchEvent(Object.assign(new Event("pointerenter"), { pointerType }));
}
function leave(el, pointerType = "mouse", buttons = 0) {
  el.hovered = false;
  el.dispatchEvent(Object.assign(new Event("pointerleave"), { pointerType, buttons }));
}

async function testPosition(button) {
  const panel = body.lastElementChild;
  const before = panel.style.top;
  button.rect = { left: 60, right: 84, top: 200, bottom: 225 };
  scroll(new Element()); // Sidebar
  scroll(second.querySelector(".ma-slot"));
  scroll(panel.lastElementChild);
  assert.equal(body.lastElementChild, panel);
  assert.equal(panel.style.top, before, "unrelated scrolls do not reposition the panel");
  scroll(viewer); // Automatic scrolling during a streaming reply
  assert.equal(body.lastElementChild, panel);
  assert.equal(panel.style.top, "233px");
  button.rect = { ...button.rect, top: 205, bottom: 230 };
  scroll(button.parentElement);
  assert.equal(panel.style.top, "238px");
  viewer.rect = { left: 0, right: 390, top: 230, bottom: 600 };
  scroll(viewer);
  assert.equal(body.childElementCount, 0, "clipped behind the chat header");
  viewer.rect = null;

  const vv = window.visualViewport = Object.assign(new EventTarget(), {
    offsetLeft: 40, offsetTop: 100, width: 256, height: 300,
  });
  click(button);
  await tick();
  const mobile = body.lastElementChild;
  function assertInViewport() {
    const x = parseFloat(mobile.style.left), y = parseFloat(mobile.style.top);
    assert.equal(body.lastElementChild, mobile);
    assert.ok(mobile.offsetWidth > 0 && mobile.offsetHeight > 0);
    assert.ok(x >= vv.offsetLeft && x + mobile.offsetWidth <= vv.offsetLeft + vv.width);
    assert.ok(y >= vv.offsetTop && y + mobile.offsetHeight <= vv.offsetTop + vv.height);
  }
  assertInViewport();
  vv.height = 135;
  vv.dispatchEvent(new Event("resize"));
  assertInViewport();
  vv.offsetTop = 195;
  vv.dispatchEvent(new Event("scroll"));
  assertInViewport();
  vv.height = 40; // Neither side has room for the panel.
  vv.dispatchEvent(new Event("resize"));
  assertInViewport();
  button.rect = { ...button.rect, top: 235, bottom: 260 };
  scroll(document);
  assert.equal(body.childElementCount, 0);
  window.visualViewport = null;
  button.rect = null;
  click(button);
  button.isConnected = false;
  scroll(window);
  assert.equal(body.childElementCount, 0);
  button.isConnected = true;
  await tick();
}

async function test() {
  for (const bad of [{ enabled: false }, { state: "error" }, { web_proxy_url: "/plugins/other/" },
    { web_proxy_url: "https://outside.example/" }, { message_actions: [{ ...inspect, path: "/../bad" }] }]) {
    actions.configure({ plugins: [{ ...plugin, ...bad }] });
    assert.equal(box.querySelectorAll().length, 0);
  }
  const payload = { plugins: [plugin, other] };
  actions.configure(payload);
  const [topic, message] = first.querySelectorAll();
  assert.deepEqual(first.querySelectorAll().map(b => b.title), ["Inspect", "Message"]);
  actions.hydrate(box.children);
  actions.configure(payload);
  assert.equal(first.querySelectorAll()[0], topic);
  assert.equal(requests.length, 0);

  reply = { badges: { e1: { value: "12K", exact: "12,000" } } };
  intersect(observed);
  intersect(observed);
  await advance(150);
  assert.equal(requests.length, 1);
  const { url, init } = requests[0];
  assert.equal(url, "/plugins/demo/checks?view=summary&lang=en&topic_id=e1");
  assert.equal(init.method, "GET");
  assert.equal(init.redirect, "error");
  assert.equal(init.mode, "same-origin");
  assert.deepEqual({ ...init.headers }, { "X-Calico-Message-Action": "inspect" });
  assert.equal(topic.title, "Inspect · 12,000");
  assert.equal(second.querySelectorAll()[0].lastElementChild.textContent, "12K");

  reply = "pending";
  click(second.querySelectorAll()[0]);
  assert.equal(requests.at(-1).url, "/plugins/demo/checks?view=detail&lang=en&topic_id=e1");
  assert.deepEqual({ ...requests.at(-1).init.headers }, { "X-Calico-Message-Action": "inspect" });
  click(topic);
  assert.equal(requests.length, 2, "switching buttons for the same topic shares the in-flight request");
  reply = { title: "<img>", metrics: [{ label: "Size", value: "12K", exact: "12,000" }],
    groups: [{ title: "<script>", collapsed: true, rows: [{ label: "Checks", value: "12" }] }] };
  resume();
  await tick();
  const panel = body.lastElementChild;
  assert.equal(panel.children[0].children[0].textContent, "<img>");
  assert.equal(panel.lastElementChild.children[0].children[0].lastElementChild.title, "12,000");
  assert.equal(panel.lastElementChild.children[1].children[0].children[0].textContent, "<script>");
  esc();
  assert.equal(body.childElementCount, 0);
  click(topic);
  await tick();
  assert.equal(requests.length, 2);
  await testPosition(topic);
  assert.equal(requests.length, 2, "successful details are cached");
  assert.equal(pluginFetches, 0);

  reply = "error";
  const entry = second.querySelectorAll()[1];
  click(entry);
  await tick();
  assert.equal(requests.at(-1).url, "/plugins/other/read?view=detail&lang=en&message_id=e2");
  assert.deepEqual({ ...requests.at(-1).init.headers }, { "X-Calico-Message-Action": "inspect" });
  assert.equal(body.lastElementChild.lastElementChild.children[0].textContent, "common.loadFailed");
  assert.equal(pluginFetches, 1);
  esc();
  reply = { note: "Recovered" };
  click(entry);
  await tick();
  assert.equal(requests.length, 4, "failed details can be retried immediately");
  assert.equal(body.lastElementChild.lastElementChild.children[0].textContent, "Recovered");
  lang = "zh";
  actions.configure(payload);
  assert.equal(first.querySelectorAll()[0].title, "Localized");
  box.children[0].dataset.threadRoot = "e3";
  actions.hydrate(box.children);
  assert.deepEqual(first.querySelectorAll().map(b => b.title), ["Localized", "Message"]);
  reply = "pending";
  click(first.querySelectorAll()[1]);
  actions.configure({ plugins: [] });
  assert.equal(requests.at(-1).init.signal.aborted, true);
  resume();
  await tick();
  assert.equal(body.childElementCount, 0);
  assert.equal(first.children.length, 2);
  assert.equal(box.querySelectorAll().length, 0);

  assert.equal(pluginFetches, 1, "teardown does not fetch plugins");
  await testBadges();
  await testIconsAndClickOnly();
}

async function testIconsAndClickOnly() {
  requests.length = pluginFetches = 0;
  lang = "en";
  const icons = ["gauge", "chart", "activity", "unknown"];
  const message_actions = icons.map(icon => ({ id: icon, title: icon, icon, scope: "message", path: "/" + icon }));
  actions.configure({ plugins: [{ ...plugin, message_actions }] });
  const [gauge, chart, activity, fallback] = first.querySelectorAll();
  for (const [button, path] of [[gauge, "m12 14 4-4"], [chart, "M3 3v18h18"], [activity, "M22 12h-4"], [fallback, "M12 22v-5"]]) {
    const svg = button.children[0].svg;
    assert.match(svg, /<svg viewBox="0 0 24 24" aria-hidden="true">/);
    assert.ok(svg.includes(path), button.title);
  }
  reply = { metrics: [{ label: "Rate", value: "12K", exact: "12,000" }],
    groups: [{ title: "Overview", collapsed: true }] };
  // Hovering over a button with mouse, touch, or pen must NEVER auto-popup a dialog or fire detail requests.
  for (const pointerType of ["mouse", "touch", "pen"]) {
    enter(gauge, pointerType);
    await advance(600);
    assert.equal(body.childElementCount, 0, `${pointerType} hover must not auto-open message action dialog`);
    assert.equal(requests.length, 0, `${pointerType} hover must not trigger detail requests`);
    leave(gauge, pointerType);
  }
  assert.equal(getEventListeners(gauge, "pointerenter").length, 0, "message action buttons must not bind hover-preview listeners");
  assert.equal(getEventListeners(gauge, "pointerleave").length, 0, "message action buttons must not bind hover-leave listeners");

  // Explicit click opens dialog, suppresses native title while expanded, focuses dismiss, and toggles closed.
  click(gauge);
  await tick();
  const panel = body.lastElementChild;
  assert.ok(panel);
  assert.equal(gauge["aria-expanded"], "true");
  assert.equal(gauge.getAttribute("title"), null);
  assert.equal(gauge["aria-label"], "gauge");
  assert.equal(document.activeElement, panel.children[0].lastElementChild);
  assert.equal(requests.length, 1);
  // Hovering another button while open does NOT hijack the panel.
  enter(chart);
  await advance(500);
  assert.equal(body.lastElementChild, panel);
  assert.equal(requests.length, 1);
  // Clicking the same button closes and restores focus + title.
  click(gauge);
  assert.equal(body.childElementCount, 0);
  assert.equal(gauge["aria-expanded"], "false");
  assert.equal(gauge.title, "gauge");
  assert.equal(document.activeElement, gauge);

  // Clicking outside closes the panel; leaving chat closes the panel; Escape restores focus.
  click(chart);
  await tick();
  assert.equal(chart["aria-expanded"], "true");
  esc();
  assert.equal(body.childElementCount, 0);
  assert.equal(document.activeElement, chart);

  click(activity);
  await tick();
  document.dispatchEvent(new Event("pointerdown"));
  assert.equal(body.childElementCount, 0);

  // Shared topic buttons reuse in-flight and cached detail on explicit click.
  requests.length = 0;
  box.children[0].dataset.threadRoot = "e1";
  actions.configure({ plugins: [plugin] });
  const [a] = first.querySelectorAll(), [b] = second.querySelectorAll();
  reply = "pending";
  click(a);
  const topicPanel = body.lastElementChild;
  assert.equal(requests.length, 1);
  click(b);
  assert.equal(body.lastElementChild, topicPanel);
  assert.equal(a["aria-expanded"], "false");
  assert.equal(a.title, "Inspect");
  assert.equal(b["aria-expanded"], "true");
  assert.equal(b.getAttribute("title"), null);
  assert.equal(requests.length, 1, "switching clicked buttons for one topic shares the in-flight detail");
  reply = { note: "Shared" };
  resume();
  await tick();
  assert.equal(topicPanel.lastElementChild.children[0].textContent, "Shared");

  reply = { badges: { e1: { value: "12K", exact: "12,000" } } };
  intersect(observed);
  await advance(150);
  assert.equal(a.title, "Inspect · 12,000");
  assert.equal(b["aria-label"], "Inspect · 12,000");
  assert.equal(b.getAttribute("title"), null, "badge updates cannot restore a tooltip over the open panel");
  click(a);
  assert.equal(body.lastElementChild, topicPanel);
  assert.equal(requests.length, 2, "switching back reuses cached detail");
  esc();
  assert.equal(a.title, "Inspect · 12,000");

  actions.configure(null);
  assert.equal(timers.size, 0);
  for (const event of ["keydown", "resize", "scroll"]) assert.equal(getEventListeners(window, event).length, 0);
  assert.equal(getEventListeners(document, "pointerdown").length, 0);
}

async function testBadges() {
  // Unchanged badges back off, but a newly visible topic gets a prompt refresh.
  requests.length = 0;
  pluginFetches = 0;
  reply = { badges: { e1: { value: "12" } } };
  actions.configure({ plugins: [plugin] });
  intersect([observed[1]]);
  await advance(30150);
  assert.equal(requests.length, 2);
  intersect(observed);
  await advance(150);
  assert.equal(requests.length, 3);
  assert.deepEqual(new URLSearchParams(requests.at(-1).url.split("?")[1]).getAll("topic_id"), ["e1", "e3"]);

  // Keep the intersection set unchanged while the chat is parked, as on WebKit.
  click(first.querySelectorAll()[0]);
  await tick();
  assert.equal(body.childElementCount, 1);
  context.view = "auto";
  actions.syncView();
  assert.equal(body.childElementCount, 0);
  await advance(60000);
  assert.equal(requests.length, 4);
  context.view = "calico";
  actions.syncView();
  await advance(150);
  assert.equal(requests.length, 5);
  await advance(60000);
  assert.equal(requests.length, 7, "polling continues after returning to chat");
  assert.equal(pluginFetches, 0, "no periodic plugin probes");

  document.hidden = true;
  document.dispatchEvent(new Event("visibilitychange"));
  await advance(60000);
  assert.equal(requests.length, 7);
  assert.equal(pluginFetches, 0);
  document.hidden = false;
  document.dispatchEvent(new Event("visibilitychange"));
  assert.equal(pluginFetches, 1);
  reply = "error";
  await advance(150);
  assert.equal(requests.length, 8);
  assert.equal(pluginFetches, 2, "a failed badge rechecks the plugin");
  assert.equal(second.querySelectorAll()[0].lastElementChild.textContent, "");
  await advance(60000);
  assert.equal(requests.length, 10);
  assert.equal(pluginFetches, 2, "repeated failures do not cause periodic plugin probes");
  actions.configure({ plugins: [{ ...plugin, state: "stopped" }] });
  assert.equal(timers.size, 0);
  assert.equal(box.querySelectorAll().length, 0);
  document.dispatchEvent(new Event("visibilitychange"));
  assert.equal(pluginFetches, 2, "no listener remains after removing actions");
}
test().catch(error => { console.error(error); process.exitCode = 1; }).finally(() => actions.configure(null));
