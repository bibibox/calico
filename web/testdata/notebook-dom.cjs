// A small real DOM (selectors, moves, rects, animations) for the notebook's tests, and the page's script booted on it.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const i18nSrc = fs.readFileSync(path.join(__dirname, "..", "i18n.js"), "utf8");
const appSrc = require("../../scripts/web-bundle.cjs").readWebAppJS(path.join(__dirname, "..", ".."));
const cacheSrc = fs.readFileSync(path.join(__dirname, "..", "cache.js"), "utf8");

function decodeEnt(s) {
  return String(s || "")
    .replace(/&quot;/g, '"')
    .replace(/&#39;/g, "'")
    .replace(/&lt;/g, "<")
    .replace(/&gt;/g, ">")
    .replace(/&amp;/g, "&");
}

function makeMiniDOM() {
  const VOID_TAGS = new Set(["IMG", "INPUT", "BR", "HR", "META", "LINK", "PATH", "CIRCLE", "LINE", "RECT", "POLYLINE", "POLYGON"]);
  const SVG_TAGS = new Set(["SVG", "PATH", "CIRCLE", "LINE", "RECT", "G", "POLYLINE", "POLYGON"]);
  const byId = new Map();
  let rwLog = null;
  let animLog = [];
  let moveBeforeCalls = [];
  let roCallbacks = [];

  function parseSelectorAtom(sel) {
    const out = { tag: "", id: "", classes: [], attrs: [], notClasses: [] };
    let s = sel.trim();
    const idm = s.match(/^#([a-zA-Z0-9_-]+)$/);
    if (idm) { out.id = idm[1]; return out; }
    // Handle :not(.cls)
    s = s.replace(/:not\(\.([a-zA-Z0-9_-]+)\)/g, (_, c) => { out.notClasses.push(c); return ""; });
    // Attributes [k] or [k="v"]
    s = s.replace(/\[([a-zA-Z0-9_-]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\]]*)))?\]/g, (_, k, v1, v2, v3) => {
      const val = v1 !== undefined ? v1 : v2 !== undefined ? v2 : v3;
      out.attrs.push([k, val]);
      return "";
    });
    // IDs
    s = s.replace(/#([a-zA-Z0-9_-]+)/g, (_, id) => { out.id = id; return ""; });
    // Classes
    s = s.replace(/\.([a-zA-Z0-9_-]+)/g, (_, c) => { out.classes.push(c); return ""; });
    out.tag = s.trim().toUpperCase();
    return out;
  }

  function matchAtom(el, atom) {
    if (!el || el.nodeType !== 1) return false;
    if (atom.tag && atom.tag !== "*" && el.tagName !== atom.tag) return false;
    if (atom.id && el.id !== atom.id) return false;
    for (const c of atom.classes) if (!el.classList.contains(c)) return false;
    for (const c of atom.notClasses) if (el.classList.contains(c)) return false;
    for (const [k, v] of atom.attrs) {
      if (!el.hasAttribute(k)) return false;
      if (v !== undefined && el.getAttribute(k) !== v) return false;
    }
    return true;
  }

  function matchSingle(el, sel, scopeRoot) {
    const raw = sel.trim();
    if (!raw) return false;
    // Tokenize combinators: " > " or " "
    const parts = [];
    let buf = "", comb = "", i = 0;
    while (i < raw.length) {
      const ch = raw[i];
      if (ch === ">") {
        if (buf.trim()) parts.push({ comb, atom: parseSelectorAtom(buf.trim()) });
        buf = ""; comb = ">"; i++;
        while (i < raw.length && raw[i] === " ") i++;
      } else if (ch === " ") {
        while (i < raw.length && raw[i] === " ") i++;
        if (raw[i] === ">") continue;
        if (buf.trim()) { parts.push({ comb, atom: parseSelectorAtom(buf.trim()) }); buf = ""; comb = " "; }
      } else {
        buf += ch; i++;
      }
    }
    if (buf.trim()) parts.push({ comb, atom: parseSelectorAtom(buf.trim()) });
    if (!parts.length) return false;
    let idx = parts.length - 1;
    let cur = el;
    if (!matchAtom(cur, parts[idx].atom)) return false;
    while (idx > 0) {
      const rel = parts[idx].comb;
      const targetAtom = parts[idx - 1].atom;
      if (rel === ">") {
        cur = cur.parentNode;
        if (targetAtom.tag === ":SCOPE") {
          if (cur !== scopeRoot) return false;
        } else if (!cur || !matchAtom(cur, targetAtom)) return false;
      } else {
        let p = cur.parentNode, hit = null;
        while (p) {
          if (matchAtom(p, targetAtom)) { hit = p; break; }
          p = p.parentNode;
        }
        if (!hit) return false;
        cur = hit;
      }
      idx--;
    }
    return true;
  }

  function matchesSelector(el, selector, scopeRoot) {
    for (const part of String(selector || "").split(",")) {
      if (matchSingle(el, part, scopeRoot)) return true;
    }
    return false;
  }

  class MiniElement {
    constructor(tag = "DIV", id = "") {
      this.nodeType = 1;
      this.tagName = String(tag || "DIV").toUpperCase();
      this.namespaceURI = SVG_TAGS.has(this.tagName) ? "http://www.w3.org/2000/svg" : "http://www.w3.org/1999/xhtml";
      this._attrs = new Map();
      this._classes = new Set();
      this._styles = new Map();
      this._listeners = new Map();
      this._children = [];
      this._text = "";
      this._inert = false;
      this._rect = null;
      this.parentNode = null;
      this.hidden = false;
      this.disabled = false;
      this.open = false;
      this.tabIndex = 0;
      this.value = "";
      this.placeholder = "";
      this.checked = false;
      this.scrollTop = 0;
      this.scrollHeight = 320;
      this.clientHeight = 320;
      this.clientWidth = 260;
      this.offsetWidth = 260;
      this.offsetHeight = 32;
      this.offsetParent = {};
      this._onInnerHTMLSet = null;
      this._onDotDetach = null;
      const self = this;
      this.style = {
        transform: "", opacity: "", transition: "", height: "", width: "",
        setProperty(k, v) { self._styles.set(k, String(v)); },
        removeProperty(k) { self._styles.delete(k); },
        getPropertyValue(k) { return self._styles.get(k) || ""; },
      };
      this.dataset = new Proxy({}, {
        get(_, prop) {
          if (typeof prop !== "string") return undefined;
          const attr = "data-" + prop.replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
          return self._attrs.has(attr) ? self._attrs.get(attr) : undefined;
        },
        set(_, prop, val) {
          const attr = "data-" + String(prop).replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
          self.setAttribute(attr, String(val));
          return true;
        },
        deleteProperty(_, prop) {
          const attr = "data-" + String(prop).replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
          self.removeAttribute(attr);
          return true;
        },
        has(_, prop) {
          if (typeof prop !== "string") return false;
          const attr = "data-" + prop.replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
          return self._attrs.has(attr);
        },
      });
      this.classList = {
        add(...cs) { for (const c of cs) if (c) self._classes.add(c); self._syncClassAttr(); },
        remove(...cs) { for (const c of cs) self._classes.delete(c); self._syncClassAttr(); },
        toggle(c, force) {
          const on = force === undefined ? !self._classes.has(c) : !!force;
          if (on) self._classes.add(c); else self._classes.delete(c);
          self._syncClassAttr();
          return on;
        },
        contains(c) { return self._classes.has(c); },
        toString() { return [...self._classes].join(" "); },
      };
      if (id) this.setAttribute("id", id);
    }
    _syncClassAttr() {
      const s = [...this._classes].join(" ");
      if (s) this._attrs.set("class", s);
      else this._attrs.delete("class");
    }
    get id() { return this._attrs.get("id") || ""; }
    set id(v) { if (v) this.setAttribute("id", String(v)); else this.removeAttribute("id"); }
    get className() { return [...this._classes].join(" "); }
    set className(v) {
      this._classes.clear();
      for (const c of String(v || "").trim().split(/\s+/)) if (c) this._classes.add(c);
      this._syncClassAttr();
    }
    get inert() { return this._inert; }
    set inert(v) {
      this._inert = !!v;
      if (this._inert) this._attrs.set("inert", "");
      else this._attrs.delete("inert");
    }
    get attributes() {
      return [...this._attrs.entries()].map(([name, value]) => ({ name, value }));
    }
    setAttribute(k, v) {
      const key = String(k), val = String(v);
      this._attrs.set(key, val);
      if (key === "class") {
        this._classes.clear();
        for (const c of val.trim().split(/\s+/)) if (c) this._classes.add(c);
      } else if (key === "inert") {
        this._inert = true;
      } else if (key === "id") {
        byId.set(val, this);
      }
    }
    getAttribute(k) { return this._attrs.has(k) ? this._attrs.get(k) : null; }
    hasAttribute(k) { return this._attrs.has(k); }
    removeAttribute(k) {
      this._attrs.delete(k);
      if (k === "class") this._classes.clear();
      if (k === "inert") this._inert = false;
    }
    get children() { return this._children; }
    get childNodes() { return this._children; }
    get firstChild() { return this._children[0] || null; }
    get firstElementChild() { return this._children[0] || null; }
    get nextSibling() {
      if (!this.parentNode) return null;
      const i = this.parentNode._children.indexOf(this);
      return i >= 0 ? (this.parentNode._children[i + 1] || null) : null;
    }
    get nextElementSibling() { return this.nextSibling; }
    get parentElement() { return this.parentNode && this.parentNode.nodeType === 1 ? this.parentNode : null; }
    get isConnected() {
      let c = this;
      while (c) { if (c === doc.body || c === doc.documentElement) return true; c = c.parentNode; }
      return false;
    }
    get textContent() {
      if (!this._children.length) return this._text;
      return this._children.map((c) => c.textContent).join("");
    }
    set textContent(v) {
      this._children.length = 0;
      this._text = String(v ?? "");
    }
    get innerHTML() {
      const ser = (n) => {
        const tag = n.tagName.toLowerCase();
        const attrs = [...n._attrs.entries()].map(([k, v]) => (v === "" && k === "inert") ? " inert" : ` ${k}="${v.replace(/"/g, "&quot;")}"`).join("");
        if (!n._children.length && !n._text && VOID_TAGS.has(n.tagName)) return `<${tag}${attrs}/>`;
        const inner = n._children.length ? n._children.map(ser).join("") : n._text;
        return `<${tag}${attrs}>${inner}</${tag}>`;
      };
      return this._children.length ? this._children.map(ser).join("") : this._text;
    }
    set innerHTML(html) {
      if (this._onInnerHTMLSet) this._onInnerHTMLSet(html);
      this._children.length = 0;
      this._text = "";
      parseHTMLInto(String(html || ""), this);
    }
    append(...nodes) { for (const n of nodes) this.appendChild(n); }
    appendChild(node) { return this.insertBefore(node, null); }
    insertBefore(node, ref) {
      if (ref !== null && ref !== undefined && ref.parentNode !== this) {
        throw new Error("NotFoundError: ref is not a child of this node");
      }
      if (node.parentNode) {
        if (node._onDotDetach) node._onDotDetach("insertBefore");
        const oldIdx = node.parentNode._children.indexOf(node);
        if (oldIdx >= 0) node.parentNode._children.splice(oldIdx, 1);
      }
      node.parentNode = this;
      if (ref === null || ref === undefined) this._children.push(node);
      else {
        const idx = this._children.indexOf(ref);
        this._children.splice(idx, 0, node);
      }
      return node;
    }
    moveBefore(node, ref) {
      if (!node.isConnected || !this.isConnected) throw new Error("HierarchyRequestError: moveBefore requires connected nodes");
      if (ref !== null && ref !== undefined && ref.parentNode !== this) throw new Error("NotFoundError: ref is not a child of this node");
      moveBeforeCalls.push({ parent: this, node, ref: ref || null });
      const oldParent = node.parentNode;
      if (oldParent) {
        const oldIdx = oldParent._children.indexOf(node);
        if (oldIdx >= 0) oldParent._children.splice(oldIdx, 1);
      }
      node.parentNode = this;
      if (ref === null || ref === undefined) this._children.push(node);
      else {
        const idx = this._children.indexOf(ref);
        this._children.splice(idx, 0, node);
      }
    }
    removeChild(node) {
      if (node._onDotDetach) node._onDotDetach("removeChild");
      const i = this._children.indexOf(node);
      if (i >= 0) this._children.splice(i, 1);
      node.parentNode = null;
      return node;
    }
    remove() { if (this.parentNode) this.parentNode.removeChild(this); }
    replaceWith(next) {
      if (!this.parentNode) return;
      this.parentNode.insertBefore(next, this);
      this.parentNode.removeChild(this);
    }
    isEqualNode(other) {
      if (!other || other.nodeType !== 1 || this.tagName !== other.tagName) return false;
      if (this._attrs.size !== other._attrs.size) return false;
      for (const [k, v] of this._attrs) if (!other._attrs.has(k) || other._attrs.get(k) !== v) return false;
      if (this._children.length !== other._children.length) return false;
      if (!this._children.length) return this._text === other._text;
      for (let i = 0; i < this._children.length; i++) if (!this._children[i].isEqualNode(other._children[i])) return false;
      return true;
    }
    matches(sel) { return matchesSelector(this, sel, null); }
    closest(sel) { let c = this; while (c) { if (c.matches(sel)) return c; c = c.parentNode; } return null; }
    contains(n) { let c = n; while (c) { if (c === this) return true; c = c.parentNode; } return false; }
    querySelectorAll(sel) {
      const out = [];
      const walk = (node) => {
        for (const c of node._children) {
          if (matchesSelector(c, sel, this)) out.push(c);
          walk(c);
        }
      };
      walk(this);
      return out;
    }
    querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
    addEventListener(t, fn) { if (!this._listeners.has(t)) this._listeners.set(t, []); this._listeners.get(t).push(fn); }
    removeEventListener(t, fn) { const l = this._listeners.get(t); if (l) { const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); } }
    dispatchEvent(ev) {
      const e = { defaultPrevented: false, stopped: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() { this.stopped = true; }, target: this, currentTarget: this, ...ev };
      for (const fn of [...(this._listeners.get(e.type) || [])]) fn(e);
      return e;
    }
    focus() { doc.activeElement = this; }
    blur() { if (doc.activeElement === this) doc.activeElement = null; }
    select() {}
    scrollTo() {}
    scrollIntoView() {}
    getBoundingClientRect() {
      if (rwLog) rwLog.push({ op: "R", el: this });
      if (typeof this._rect === "function") return this._rect(this);
      if (this._rect) return this._rect;
      return computeDefaultRect(this);
    }
    animate(keyframes, options) {
      if (rwLog) rwLog.push({ op: "W", el: this, keyframes, options });
      let resolveFin, rejectFin;
      const finished = new Promise((res, rej) => { resolveFin = res; rejectFin = rej; });
      finished.catch(() => {});
      const rec = {
        el: this, keyframes, options, cancelled: false, finishedState: false,
        onfinish: null, oncancel: null, finished,
        effect: { getComputedTiming: () => ({ progress: 0.5 }) },
        cancel() {
          if (this.cancelled || this.finishedState) return;
          this.cancelled = true;
          this.oncancel?.();
          rejectFin(new Error("AbortError"));
        },
        finish() {
          if (this.cancelled || this.finishedState) return;
          this.finishedState = true;
          this.onfinish?.();
          resolveFin(this);
        },
      };
      animLog.push(rec);
      return rec;
    }
    getAnimations() { return []; }
  }

  function parseHTMLInto(html, root) {
    const stack = [root];
    const tokenRe = /<(\/?)([a-zA-Z][a-zA-Z0-9-]*)([^>]*?)(\/?)>|([^<]+)/g;
    let m;
    while ((m = tokenRe.exec(html)) !== null) {
      const parent = stack[stack.length - 1];
      if (m[5] !== undefined) {
        const txt = decodeEnt(m[5]);
        if (txt && !parent._children.length) parent._text += txt;
        continue;
      }
      const isClose = m[1] === "/";
      const tag = m[2].toUpperCase();
      const rawAttrs = m[3] || "";
      const selfClose = m[4] === "/" || VOID_TAGS.has(tag);
      if (isClose) {
        for (let i = stack.length - 1; i > 0; i--) {
          if (stack[i].tagName === tag) { stack.length = i; break; }
        }
        continue;
      }
      const el = new MiniElement(tag);
      const attrRe = /([a-zA-Z0-9_:-]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+)))?/g;
      let am;
      while ((am = attrRe.exec(rawAttrs)) !== null) {
        const k = am[1];
        const v = am[2] !== undefined ? decodeEnt(am[2]) : am[3] !== undefined ? decodeEnt(am[3]) : am[4] !== undefined ? decodeEnt(am[4]) : "";
        el.setAttribute(k, v);
      }
      el.parentNode = parent;
      parent._children.push(el);
      if (!selfClose) stack.push(el);
    }
  }

  // Deterministic vertical geometry layout calculator for real FLIP rects!
  function computeDefaultRect(target) {
    const thList = byId.get("calico-threads-list");
    const npRef = byId.get("np-ref");
    const notesPane = byId.get("notes-pane");
    const exp = notesPane?.classList.contains("is-expanded");
    let y = 60;
    const rects = new Map();
    const layoutCard = (card) => {
      const top = y;
      let h = 30;
      const wkList = card.querySelector(".th-wk-list");
      if (wkList) {
        let wy = top + 30;
        for (const li of wkList.children) {
          rects.set(li, { top: wy, bottom: wy + 24, left: 1160, right: 1400, width: 240, height: 24 });
          wy += 25;
          h += 25;
        }
      } else if (card.querySelector(".th-wk-sub")) {
        h += 22;
      }
      rects.set(card, { top, bottom: top + h, left: 1160, right: 1400, width: 240, height: h });
      y += h + 2;
    };
    const layoutContainer = (container) => {
      for (const ch of container.children) {
        if (ch.classList.contains("th-card")) {
          layoutCard(ch);
        } else if (ch.classList.contains("np-th-calm-sep")) {
          rects.set(ch, { top: y, bottom: y + 1, left: 1160, right: 1400, width: 240, height: 1 });
          y += 13;
        } else if (ch.classList.contains("np-fold-more")) {
          if (!exp) {
            // Inside grid-template-rows: 0fr, inner cards still report non-zero height in real browsers!
            let hiddenY = y;
            for (const c of ch.querySelectorAll(".th-card")) {
              rects.set(c, { top: hiddenY, bottom: hiddenY + 30, left: 1160, right: 1400, width: 240, height: 30 });
              hiddenY += 32;
            }
            const sec = ch.querySelector(".np-th-sec-inactive");
            if (sec) rects.set(sec, { top: y, bottom: y + 26, left: 1160, right: 1400, width: 240, height: 26 });
            continue;
          }
          const sub = ch.querySelector(".np-fold-inner > .np-th-sublist");
          if (sub) { layoutContainer(sub); continue; }
          const sec = ch.querySelector(".np-th-sec-inactive");
          if (sec) {
            const secTop = y;
            y += 26;
            const inactSub = sec.querySelector(".np-th-inactive-body-inner > .np-th-sublist");
            if (sec.classList.contains("is-open") && inactSub) {
              layoutContainer(inactSub);
            } else if (inactSub) {
              let hy = y;
              for (const c of inactSub.querySelectorAll(".th-card")) {
                rects.set(c, { top: hy, bottom: hy + 30, left: 1160, right: 1400, width: 240, height: 30 });
                hy += 32;
              }
            }
            rects.set(sec, { top: secTop, bottom: y, left: 1160, right: 1400, width: 240, height: Math.max(26, y - secTop) });
            continue;
          }
          if (ch.querySelector(".np-th-search-more")) y += 28;
        } else if (ch.classList.contains("np-empty") || ch.classList.contains("np-skel-row")) {
          y += 26;
        }
      }
    };
    if (thList) layoutContainer(thList);
    if (npRef && !npRef.hidden) {
      rects.set(npRef, { top: y + 10, bottom: y + 150, left: 1160, right: 1400, width: 240, height: 140 });
      y += 150;
    }
    if (notesPane) {
      rects.set(notesPane, { top: 44, bottom: 44 + Math.max(180, y), left: 1140, right: 1420, width: 280, height: Math.max(180, y) });
    }
    return rects.get(target) || { top: 0, bottom: 20, left: 0, right: 240, width: 240, height: 20 };
  }

  const docSubBySel = new Map();
  const doc = {
    documentElement: new MiniElement("HTML", "html"),
    body: new MiniElement("BODY", "body"),
    hidden: false, visibilityState: "visible", activeElement: null,
    createElement: (t) => new MiniElement(t),
    createTextNode: (t) => ({ nodeType: 3, textContent: String(t || "") }),
    createDocumentFragment: () => new MiniElement("#FRAGMENT"),
    getElementById: (id) => getEl(id),
    querySelector(sel) {
      if (sel === "dialog[open]" || String(sel || "").includes(":focus")) return null;
      const m = String(sel || "").match(/^#([a-zA-Z0-9_-]+)$/);
      if (m) return getEl(m[1]);
      const hit = doc.body.querySelector(sel);
      if (hit) return hit;
      if (!docSubBySel.has(sel)) docSubBySel.set(sel, new MiniElement("DIV"));
      return docSubBySel.get(sel);
    },
    querySelectorAll: (sel) => doc.body.querySelectorAll(sel),
    addEventListener() {}, removeEventListener() {},
  };
  doc.documentElement.appendChild(doc.body);

  const getEl = (id, tag = "DIV") => {
    if (!byId.has(id)) { const el = new MiniElement(tag, id); byId.set(id, el); }
    return byId.get(id);
  };

  // Build real nested notebook DOM hierarchy matching web/index.html
  const appEl = getEl("app", "DIV");
  const vCalico = getEl("v-calico", "SECTION");
  const calicoTop = new MiniElement("HEADER"); calicoTop.className = "calico-top";
  const superBody = new MiniElement("DIV", "super-body"); superBody.className = "super-body";
  const superThread = getEl("super-thread", "DIV");
  superBody.appendChild(superThread);
  const notesPane = getEl("notes-pane", "ASIDE"); notesPane.className = "notepane";
  const npHead = getEl("np-head", "HEADER");
  const npBody = getEl("np-body", "DIV");
  const npSecTasks = getEl("np-sec-tasks", "SECTION");
  const npPanelThreads = getEl("np-panel-threads", "DIV");
  const thPopList = getEl("calico-threads-list", "DIV"); thPopList.className = "np-th-list th-pop-list";
  const npPanelPins = getEl("np-panel-pins", "DIV"); npPanelPins.hidden = true;
  const npPinsList = getEl("np-pins-list", "DIV");
  npPanelThreads.append(thPopList);
  npPanelPins.appendChild(npPinsList);
  npSecTasks.append(npPanelThreads, npPanelPins);
  const npRef = getEl("np-ref", "DIV");
  const npSecTodos = getEl("np-sec-todos", "SECTION");
  const npTodosList = getEl("np-todos-list", "UL");
  npSecTodos.append(npTodosList);
  const npSecPlans = getEl("np-sec-plans", "SECTION");
  const npSecFiles = getEl("np-sec-files", "SECTION");
  const npSecTimers = getEl("np-sec-timers", "SECTION");
  const npPlansList = getEl("np-plans-list", "UL");
  const npPlansTree = getEl("np-plans-tree", "DIV");
  const npPlansGroups = getEl("np-plans-groups", "DIV");
  const npPlansFoot = getEl("np-plans-foot", "DIV");
  const npFilesList = getEl("np-files-list", "UL");
  const npTimersList = getEl("np-timers-list", "UL");
  npPlansTree.append(npPlansGroups, npPlansFoot);
  npSecPlans.append(npPlansList, npPlansTree);
  npSecFiles.append(getEl("np-files-title", "SPAN"), npFilesList);
  npSecTimers.append(getEl("np-timers-title", "SPAN"), npTimersList);
  npRef.append(npSecTodos, npSecPlans, npSecFiles, npSecTimers);
  npBody.append(npSecTasks, npRef);
  notesPane.append(npHead, npBody);
  vCalico.append(calicoTop, superBody, notesPane);
  appEl.appendChild(vCalico);
  doc.body.appendChild(appEl);

  for (const id of [
    "sidebar", "main", "side-list", "super-empty", "super-pending", "super-composer", "super-input",
    "super-jump", "super-search", "super-search-in", "super-search-list", "toasts", "open-notes-btn",
    "open-notes-dot", "calico-threads-dot", "np-threads-cnt", "np-threads-more", "np-pins-cnt", "np-pins-more",
    "np-plans-count", "np-plans-more", "np-files-count", "np-files-more", "np-timers-count", "np-timers-more",
    "np-todos-more", "np-links-list", "np-links-cnt", "np-links-more",
    "np-exp-btn", "np-date", "np-tabs", "np-tab-threads", "np-tab-pins", "np-tab-links",
    "topic-crumb", "tsb-mob-back", "tsb-pill", "tsb-title", "tsb-rename-form", "tsb-title-input", "tsb-rename-err",
    "tsb-more-btn", "tsb-more-menu", "tsb-more-list", "tsb-act-pin", "tsb-act-rename", "tsb-act-sep",
    "tsb-act-close", "tsb-exit-btn", "pending-wrap", "pending-bar", "pending-list", "worker-drawer", "file-view",
  ]) {
    const el = getEl(id);
    if (!el.parentNode) doc.body.appendChild(el);
  }

  return {
    doc, byId, getEl, notesPane, npBody, npRef, npSecTodos, npSecPlans, npSecFiles, npSecTimers, thPopList,
    setRWLog: (arr) => { rwLog = arr; },
    clearAnims: () => { animLog.length = 0; },
    getAnims: () => animLog,
    clearMoveBefore: () => { moveBeforeCalls.length = 0; },
    getMoveBefore: () => moveBeforeCalls,
    registerRO: (cb) => roCallbacks.push(cb),
    fireAllRO: () => { for (const cb of roCallbacks) cb([]); },
  };
}

// The page's script on it, with a few of its own functions on T. api: what a GET answers, by URL.
function bootNotebook({ api = () => null } = {}) {
  const dom = makeMiniDOM(), label = "web/app.js", asked = [];
  const seen = { innerHTMLSets: 0, scrollEdge: 0 };
  dom.thPopList._onInnerHTMLSet = () => { seen.innerHTMLSets++; };

  const storeMap = new Map();
  const loc = { hash: "#/calico", pathname: "/", search: "", origin: "http://127.0.0.1:18080", href: "http://127.0.0.1:18080/#/calico" };
  const sandbox = {
    console, Math, Date, JSON, Set, Map, WeakMap, WeakSet, RegExp, Error, TypeError, Promise, Number, String, Boolean, Array, Object, Symbol,
    URL, URLSearchParams, encodeURIComponent, decodeURIComponent, parseInt, parseFloat, isNaN, isFinite, queueMicrotask,
    setTimeout: () => 1, clearTimeout: () => {}, setInterval: () => 1, clearInterval: () => {},
    requestAnimationFrame: (fn) => { fn(Date.now()); return 1; }, cancelAnimationFrame: () => {},
    performance: { now: () => Date.now() },
    CSS: { escape: (s) => String(s), supports: () => false },
    document: dom.doc, location: loc,
    history: { replaceState() {}, pushState() {} },
    navigator: { userAgent: "Mozilla/5.0", language: "zh-CN", languages: ["zh-CN"] },
    localStorage: { getItem: (k) => (storeMap.has(k) ? storeMap.get(k) : null), setItem: (k, v) => storeMap.set(k, String(v)), removeItem: (k) => storeMap.delete(k) },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    matchMedia: (q) => ({ matches: q.includes("min-width: 1280px") || q.includes("hover: hover") || q.includes("pointer: fine"), addEventListener() {}, removeEventListener() {} }),
    ResizeObserver: class { constructor(cb) { this._cb = cb; dom.registerRO(cb); } observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    HTMLElement: class {},
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    addEventListener() {}, removeEventListener() {}, dispatchEvent: () => true,
    fetch: async (url) => {
      asked.push(String(url));
      const body = JSON.stringify(api(String(url)) || { ok: true, agents: [], shells: [], machines: [], dirs: [], entries: [], topics: [], threads: [], workers: [] });
      return { ok: true, status: 200, headers: { get: () => "application/json" }, text: async () => body, json: async () => JSON.parse(body) };
    },
    innerWidth: 1440, innerHeight: 900,
  };
  sandbox.window = sandbox; sandbox.self = sandbox; sandbox.globalThis = sandbox;

  const ctx = vm.createContext(sandbox);
  vm.runInContext(i18nSrc, ctx);
  vm.runInContext(cacheSrc, ctx);

  const bootMarker = "  boot();\n})();";
  assert.ok(appSrc.includes(bootMarker), label + ": expected boot() tail");
  const hook = [
    "  const __origSchedEdge = scheduleNotebookScrollEdge;",
    "  scheduleNotebookScrollEdge = () => { globalThis.__onSchedEdge(); __origSchedEdge(); };",
    "  globalThis.__T = {",
    "    init(supData, stateData = {}, opts = {}) {",
    "      booted = true; cachePreAuth = false; view = 'calico'; notesOpen = opts.notesOpen ?? true;",
    "      notesExpanded = !!opts.expanded; threadsExpanded = !!opts.expanded;",
    "      inactiveThreadsOpen = !!opts.inactiveOpen;",
    "      notesPane._slideSettleAt = 0;",
    "      notebookData = opts.notebook || { date: '2026-12-24', tasks: [], plans: [{ id: 'p1', title: 'Goal', status: 'doing' }], artifacts: [], timers: [] };",
    "      _nbLoadSettled = true;",
    "      localState = Object.assign({ agents: [], shells: [], workspaces: [], panes: [], ok: true }, stateData);",
    "      state = mergedState();",
    "      sup = normSup(supData);",
    "      _topicInfoCache = _topicRenderKeyCache = null;",
    "      invalidateCalicoThreadsMenu();",
    "      syncNotebookExpanded();",
    "      renderCalicoThreadsMenu();",
    "    },",
    "    pushSup(supData, stateData) {",
    "      if (stateData) { localState = Object.assign({ agents: [], shells: [], workspaces: [], panes: [], ok: true }, stateData); state = mergedState(); }",
    "      sup = normSup(supData);",
    "      _topicInfoCache = _topicRenderKeyCache = null;",
    "      renderCalicoThreadsMenu();",
    "    },",
    "    setExpanded(v) { notesExpanded = threadsExpanded = !!v; syncNotebookExpanded(); },",
    "    setNotesExpanded: (v) => setNotesExpanded(v),",
    "    renderNotebook: (o) => renderNotebook(o),",
    "    setNotebook(d) { notebookData = d; renderNotebook(); },",
    "    refreshSig() { renderSuper({ force: true }); return notebookLastRefreshSig; },",
    "    toggleFold: (k) => toggleNotebookRefFold(k),",
    "    toggleRef: (k) => toggleNotebookRefExpand(k),",
    "    setInactiveOpen(v) { inactiveThreadsOpen = !!v; invalidateCalicoThreadsMenu(); },",
    "    setNotesOpen(v) { notesOpen = !!v; notesPane.classList.toggle('is-hidden', !v); },",
    "    setInOuterTrans(v) { _inNotebookTransition = !!v; },",
    "    enterTopic: (r, a, t) => enterTopicFilter(r, '', a || r, { defaultBottom: true, immediate: true, fallbackTopic: t || '' }),",
    "    exitTopic: () => exitTopicFilter({ immediate: true }),",
    "    gmNotes: () => gmNotes(),",
    "    readScrollEdge: () => readNotebookScrollEdge(),",
    "    stopTrans: () => stopNotebookTransition(),",
    "    runTrans: (fn, opts) => runNotebookTransition(fn, opts),",
    "    nbKey: (el) => _nbKey(el),",
    "    fadeSize: () => _nbFadeAnims.size,",
    "    fadeFor: (el) => _nbFadeAnims.get(el) || null,",
    "    render: () => renderCalicoThreadsMenu(),",
    "    invalidate: () => invalidateCalicoThreadsMenu(),",
    "    setDemo: (v) => { globalThis.__calicoDemo = !!v; },",
    "  };",
    "})();",
  ].join("\n");
  sandbox.__onSchedEdge = () => { seen.scrollEdge++; };
  vm.runInContext(appSrc.replace(bootMarker, hook), ctx, { filename: label });
  const T = sandbox.__T;
  sandbox.CalicoI18n.setLang("zh");
  return { dom, T, seen, asked, storeMap, sandbox };
}

const flushMicrotasks = async () => { for (let i = 0; i < 6; i++) await Promise.resolve(); };
const ago = (m) => new Date(Date.now() - m * 60000).toISOString();
const mkTopic = (id, topic, extra = {}) => ({
  root_id: id, latest_id: id + "1", latest_at: ago(extra.mins ?? 2), topic, title: topic,
  total_count: 4, entry_ids: [id, id + "1"], ...extra,
});
const mkSup = (topics, extra = {}) => ({
  router: { status: "idle", alive: true },
  last_read_entry_id: "e0",
  workers: [], pending: [],
  entries: topics.flatMap((t) => [
    { id: t.root_id, role: "user", text: t.title, topic: t.topic, at: t.latest_at },
    { id: t.latest_id, role: "calico", text: t.title + " reply", topic: t.topic, re: { entry: t.root_id }, at: t.latest_at },
  ]),
  topics, ...extra, earlier: !!extra.earlier,
});

module.exports = { bootNotebook, flushMicrotasks, ago, mkTopic, mkSup };
