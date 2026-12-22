package calico

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// TestSuperEarlierAnchorInPlaceEntries verifies that GET /api/super/earlier?anchor=...
// returns a single-query `inplace_entries` slice containing all in_place user replies
// pointing to any entry ID inside the anchor window (including replies outside the
// window and unflushed in-memory replies), while enforcing thread/role isolation and
// using the entries_inplace_target index (zero N+1 / zero full-table scan).
func TestSuperEarlierAnchorInPlaceEntries(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer db.Close()

	st, err := loadState(db, dir)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	herdr := newHerdr(filepath.Join(dir, "missing-herdr.sock"), "devbox", dir)
	herdr.local.conn.dial = func(context.Context) (net.Conn, error) { return nil, errors.New("offline") }
	srv := &Server{herdr: herdr, token: "tok", home: dir, web: fstest.MapFS{}, auths: newAuth(db, "tok")}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp

	type anchorResp struct {
		Entries        []*Entry `json:"entries"`
		InPlaceEntries []*Entry `json:"inplace_entries"`
		HasOlder       bool     `json:"has_older"`
		HasNewer       bool     `json:"has_newer"`
		OldestID       string   `json:"oldest_id"`
		NewestID       string   `json:"newest_id"`
	}
	call := func(path string) (int, anchorResp, string) {
		t.Helper()
		rec := httptest.NewRecorder()
		srv.superEarlier(rec, httptest.NewRequest(http.MethodGet, path, nil))
		var resp anchorResp
		if rec.Code == 200 {
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("GET %s invalid JSON: %v\n%s", path, err, rec.Body.String())
			}
		}
		return rec.Code, resp, rec.Body.String()
	}

	now := time.Now()
	base := now.Add(-4 * time.Hour)
	for i := 1; i <= 249; i++ {
		th := mainThread
		if i == 10 {
			th = "" // legacy main-thread entry
		}
		role := "user"
		if i%2 == 0 {
			role = "calico"
		}
		e := &Entry{
			ID:     fmt.Sprintf("e%d", i),
			Thread: th,
			Role:   role,
			Text:   fmt.Sprintf("message #%d", i),
			At:     base.Add(time.Duration(i) * time.Second),
		}
		if i == 15 {
			e.Role = "user"
			e.InPlace = true
			e.Re = &Quote{Entry: "e10", Who: "Calico", Text: "message #10"}
			e.Text = "in-window in_place reply to e10"
		}
		if err := upsertEntryData(db, e); err != nil {
			t.Fatal(err)
		}
	}

	// Out-of-window in_place user reply pointing back to e10.
	if err := upsertEntryData(db, &Entry{
		ID:      "e250",
		Thread:  mainThread,
		Role:    "user",
		InPlace: true,
		Re:      &Quote{Entry: "e10", Who: "Calico", Text: "message #10"},
		Text:    "far out-of-window in_place reply to e10",
		At:      base.Add(250 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	// Normal (non-in_place) user reply to e10: must NOT appear in inplace_entries.
	if err := upsertEntryData(db, &Entry{
		ID:      "e252",
		Thread:  mainThread,
		Role:    "user",
		InPlace: false,
		Re:      &Quote{Entry: "e10", Who: "Calico", Text: "message #10"},
		Text:    "normal reply to e10",
		At:      base.Add(252 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	// Non-user role with InPlace=true: must NOT appear in inplace_entries.
	if err := upsertEntryData(db, &Entry{
		ID:      "e253",
		Thread:  mainThread,
		Role:    "calico",
		InPlace: true,
		Re:      &Quote{Entry: "e10", Who: "Calico", Text: "message #10"},
		Text:    "calico entry with in_place flag",
		At:      base.Add(253 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	// Non-main thread in_place user reply targeting e10: must NOT leak into chat:main.
	if err := upsertEntryData(db, &Entry{
		ID:      "e254",
		Thread:  "chat:other",
		Role:    "user",
		InPlace: true,
		Re:      &Quote{Entry: "e10", Who: "Calico", Text: "message #10"},
		Text:    "other thread in_place reply",
		At:      base.Add(254 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	// Out-of-window in_place user reply targeting e200 (outside anchor window e1..e30): must NOT appear.
	if err := upsertEntryData(db, &Entry{
		ID:      "e255",
		Thread:  mainThread,
		Role:    "user",
		InPlace: true,
		Re:      &Quote{Entry: "e200", Who: "Calico", Text: "message #200"},
		Text:    "in_place reply to e200",
		At:      base.Add(255 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}

	// Unflushed in-memory in_place user reply to e10 (e251) to verify sp.flush() runs first.
	st.Entries = append(st.Entries, &Entry{
		ID:      "e251",
		Thread:  mainThread,
		Role:    "user",
		InPlace: true,
		Re:      &Quote{Entry: "e10", Who: "Calico", Text: "message #10"},
		Text:    "unflushed in-memory in_place reply to e10",
		At:      base.Add(251 * time.Second),
	})
	sp.dirty = true

	// 1) Anchor around e10 with win=20 -> entries e1..e30, inplace_entries=[e15, e250, e251].
	code, resp, _ := call("/api/super/earlier?anchor=e10&win=20")
	if code != 200 {
		t.Fatalf("anchor=e10 status=%d, want 200", code)
	}
	if len(resp.Entries) != 30 || resp.OldestID != "e1" || resp.NewestID != "e30" || !resp.HasNewer {
		t.Fatalf("anchor=e10 window = len:%d [%s..%s] hasNewer:%v", len(resp.Entries), resp.OldestID, resp.NewestID, resp.HasNewer)
	}
	gotIDs := make([]string, 0, len(resp.InPlaceEntries))
	for _, e := range resp.InPlaceEntries {
		gotIDs = append(gotIDs, e.ID)
	}
	wantIDs := []string{"e15", "e250", "e251"}
	if strings.Join(gotIDs, ",") != strings.Join(wantIDs, ",") {
		t.Fatalf("anchor=e10 inplace_entries = %v, want %v", gotIDs, wantIDs)
	}

	// 2) Window with zero matching in_place replies -> non-null empty JSON array [].
	code2, resp2, raw2 := call("/api/super/earlier?anchor=e100&win=10")
	if code2 != 200 {
		t.Fatalf("anchor=e100 status=%d, want 200", code2)
	}
	if len(resp2.InPlaceEntries) != 0 || !strings.Contains(raw2, `"inplace_entries":[]`) {
		t.Fatalf("anchor=e100 inplace_entries = %+v (raw=%s), want []", resp2.InPlaceEntries, raw2)
	}

	// 3) Verify SQLite query planner uses the partial expression index entries_inplace_target.
	rows, err := db.Query(
		`EXPLAIN QUERY PLAN SELECT `+entryHistoryCols+` FROM entries `+
			`WHERE json_extract(data, '$.in_place') = 1 `+
			`AND json_extract(data, '$.re.entry') IN (?, ?, ?) `+
			`AND (+thread = ? OR +thread = '') ORDER BY n ASC`,
		"e10", "e11", "e12", mainThread,
	)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
	}
	defer rows.Close()
	var planLines []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan plan: %v", err)
		}
		planLines = append(planLines, detail)
	}
	planText := strings.Join(planLines, "\n")
	if !strings.Contains(planText, "entries_inplace_target") {
		t.Fatalf("expected EXPLAIN QUERY PLAN to use entries_inplace_target, got:\n%s", planText)
	}
}

// TestSearchJumpOffsetRegressionsWebJS verifies all 4 search-jump offset fixes
// end-to-end in web/app.js:
//  1. Cross-window in_place receipt preservation (dedup across allEntries +
//     knownEntries + anchorWin.inPlaceEntries) and tall-parent sub-receipt
//     visibility/centering + .flash highlighting (for both Calico & user parents).
//  2. iOS 18-frame keyboard dismiss animation + above-target image loading
//     does not trip premature circuit-break and settles within |centerDelta| <= 2px;
//     plus expanded hasPendingJumpRichNear coverage (>=24 siblings / >=1200px,
//     .rv-html-card.is-pending, .att-video-card:not(.is-ready), img[src] complete===false).
//  3. iOS PWA silent stuck keyboard (0 visualViewport events) + 750ms
//     forceResetStuckViewport automatic recalibration via activeJump.scheduleRecheck.
//  4. Same-window expectKbDismiss:true takes direct jump (zero smooth-scroll race),
//     prepareForJump clears stale calicoProgScrollExpect, and scrollTop writes
//     sync noteCalicoProgScrollPos(sc, false).
func TestSearchJumpOffsetRegressionsWebJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	rootDir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("abs root: %v", err)
	}

	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const rootDir = process.argv[1];
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");
const cacheSrc = fs.readFileSync(path.join(rootDir, "web", "cache.js"), "utf8");
const bundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));

const VOID_TAGS = new Set(["IMG", "INPUT", "BR", "HR", "META", "LINK", "PATH", "CIRCLE", "RECT", "ELLIPSE"]);
function unescAttr(s) {
  return String(s || "").replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
}
function escAttr(s) {
  return String(s || "").replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, ">");
}
function camelToDataAttr(prop) {
  return "data-" + String(prop).replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
}

function runSuite(label, appSrc) {
  let nowMs = 300000;
  let timerSeq = 0;
  const timers = new Map();
  let rafSeq = 1;
  const rafQueue = [];
  const storage = new Map();
  const docListeners = new Map();
  const winListeners = new Map();
  const vvListeners = new Map();
  const resizeObservers = [];
  const scrollToLog = [];
  let fetchHandler = null;
  let layoutDirty = false;
  let curVTop = 0;
  const HEADER_H = 56;
  const CHROME_H = 84; // header + composer reserve inside #app

  class TextNode {
    constructor(text) {
      this.nodeType = 3;
      this.textContent = String(text ?? "");
      Object.defineProperty(this, "parentNode", { value: null, writable: true, configurable: true, enumerable: false });
    }
    get outerHTML() { return this.textContent; }
  }

  class DomNode {
    constructor(tag = "DIV", id = "") {
      this.nodeType = tag === "#fragment" ? 11 : 1;
      this.tagName = String(tag).toUpperCase();
      this.childNodes = [];
      Object.defineProperties(this, {
        parentNode: { value: null, writable: true, configurable: true, enumerable: false },
        _calicoNodes: { value: null, writable: true, configurable: true, enumerable: false },
      });
      this._attrs = new Map();
      this._listeners = new Map();
      this._classes = new Set();
      this._hidden = false;
      this.disabled = false;
      this.checked = false;
      this.open = false;
      this.value = "";
      this._scrollTop = 0;
      this._scrollHeight = 800;
      this.scrollLeft = 0;
      this.clientWidth = 390;
      this.clientHeight = 760;
      this.offsetWidth = 390;
      this.offsetHeight = 0;
      this.offsetParent = {};
      this.naturalWidth = 0;
      this.naturalHeight = 0;
      this.complete = true;
      this._rect = null;
      this._boxH = 0;
      this._styleProps = new Map();
      const self = this;
      this.style = {
        _height: "", minHeight: "", opacity: "", transform: "", transition: "", top: "", overflow: "", colorScheme: "",
        get height() { return this._height; },
        set height(v) {
          this._height = String(v ?? "");
          if (self === appEl) {
            const px = parseFloat(this._height);
            if (Number.isFinite(px) && px > 0) {
              scroller.clientHeight = Math.max(120, Math.round(px - CHROME_H));
            }
          }
          layoutDirty = true;
        },
        setProperty(k, v) {
          self._styleProps.set(k, String(v));
          if (self === appEl && k === "--vtop") {
            const px = parseFloat(String(v || "0"));
            curVTop = Number.isFinite(px) ? Math.max(0, px) : 0;
          }
          layoutDirty = true;
        },
        getPropertyValue(k) { return self._styleProps.get(k) || ""; },
        removeProperty(k) {
          self._styleProps.delete(k);
          if (self === appEl && k === "--vtop") curVTop = 0;
          layoutDirty = true;
        },
      };
      this.classList = {
        add: (...cs) => { for (const c of cs) if (c) self._classes.add(c); self._syncClassAttr(); layoutDirty = true; },
        remove: (...cs) => { for (const c of cs) if (c) self._classes.delete(c); self._syncClassAttr(); layoutDirty = true; },
        toggle: (c, f) => {
          const on = f === undefined ? !self._classes.has(c) : !!f;
          if (on) self._classes.add(c); else self._classes.delete(c);
          self._syncClassAttr();
          layoutDirty = true;
          return on;
        },
        contains: (c) => self._classes.has(c),
        toString: () => [...self._classes].join(" "),
      };
      this.dataset = new Proxy({}, {
        get(_, prop) { return typeof prop === "string" ? self._attrs.get(camelToDataAttr(prop)) : undefined; },
        set(_, prop, val) { self._attrs.set(camelToDataAttr(prop), String(val)); return true; },
        deleteProperty(_, prop) { self._attrs.delete(camelToDataAttr(prop)); return true; },
        has(_, prop) { return typeof prop === "string" && self._attrs.has(camelToDataAttr(prop)); },
      });
      if (id) this.setAttribute("id", id);
      if (this.tagName === "TEMPLATE") this.content = new DomNode("#fragment");
    }
    get isConnected() {
      let cur = this;
      while (cur) {
        if (cur === rootEl || cur === bodyEl) return true;
        cur = cur.parentNode;
      }
      return false;
    }
    get hidden() { return this._hidden; }
    set hidden(v) { this._hidden = !!v; layoutDirty = true; }
    get scrollTop() { return this._scrollTop; }
    set scrollTop(v) {
      const maxTop = Math.max(0, (this.scrollHeight || 0) - (this.clientHeight || 0));
      this._scrollTop = Math.max(0, Math.min(maxTop, Number(v) || 0));
    }
    get scrollHeight() { if (layoutDirty && this === scroller) recomputeLayout(); return this._scrollHeight; }
    set scrollHeight(v) { this._scrollHeight = v; }
    get src() { return this._attrs.get("src") || ""; }
    set src(v) { this._attrs.set("src", String(v)); }
    get width() { return Number(this._attrs.get("width") || 0); }
    set width(v) { this._attrs.set("width", String(v)); }
    get height() { return Number(this._attrs.get("height") || 0); }
    set height(v) { this._attrs.set("height", String(v)); }
    _syncClassAttr() {
      const s = [...this._classes].join(" ");
      if (s) this._attrs.set("class", s);
      else this._attrs.delete("class");
    }
    get id() { return this._attrs.get("id") || ""; }
    set id(v) { if (v) this._attrs.set("id", String(v)); else this._attrs.delete("id"); }
    get className() { return this._attrs.get("class") || ""; }
    set className(v) {
      this._classes = new Set(String(v || "").trim().split(/\s+/).filter(Boolean));
      this._syncClassAttr();
    }
    get title() { return this._attrs.get("title") || ""; }
    set title(v) { this._attrs.set("title", String(v)); }
    get parentElement() { return this.parentNode && this.parentNode.nodeType === 1 ? this.parentNode : null; }
    get children() { return this.childNodes.filter((n) => n.nodeType === 1); }
    get childElementCount() { return this.children.length; }
    get firstChild() { return this.childNodes[0] || null; }
    get firstElementChild() { return this.children[0] || null; }
    get lastElementChild() { const cs = this.children; return cs[cs.length - 1] || null; }
    get nextSibling() {
      if (!this.parentNode) return null;
      const i = this.parentNode.childNodes.indexOf(this);
      return i >= 0 ? this.parentNode.childNodes[i + 1] || null : null;
    }
    get nextElementSibling() {
      if (!this.parentNode) return null;
      const cs = this.parentNode.childNodes;
      const i = cs.indexOf(this);
      for (let j = i + 1; j < cs.length; j++) if (cs[j].nodeType === 1) return cs[j];
      return null;
    }
    get previousElementSibling() {
      if (!this.parentNode) return null;
      const cs = this.parentNode.childNodes;
      const i = cs.indexOf(this);
      for (let j = i - 1; j >= 0; j--) if (cs[j].nodeType === 1) return cs[j];
      return null;
    }
    contains(node) {
      let cur = node;
      while (cur) { if (cur === this) return true; cur = cur.parentNode; }
      return false;
    }
    setAttribute(k, v) {
      k = String(k); v = String(v);
      if (k === "class") { this.className = v; return; }
      if (k === "hidden") { this.hidden = true; this._attrs.set(k, v); return; }
      if (k === "open") { this.open = true; this._attrs.set(k, v); return; }
      this._attrs.set(k, v);
    }
    getAttribute(k) { return this._attrs.has(k) ? this._attrs.get(k) : null; }
    hasAttribute(k) { return this._attrs.has(k); }
    removeAttribute(k) {
      if (k === "class") this._classes.clear();
      if (k === "hidden") this.hidden = false;
      if (k === "open") this.open = false;
      this._attrs.delete(k);
    }
    appendChild(node) {
      if (node.nodeType === 11) { for (const ch of [...node.childNodes]) this.appendChild(ch); return node; }
      if (node.parentNode) node.parentNode.removeChild(node);
      node.parentNode = this;
      this.childNodes.push(node);
      layoutDirty = true;
      return node;
    }
    append(...nodes) { for (const n of nodes) if (n != null) this.appendChild(typeof n === "string" ? new TextNode(n) : n); }
    insertBefore(node, ref) {
      if (!ref) return this.appendChild(node);
      if (node.nodeType === 11) { for (const ch of [...node.childNodes]) this.insertBefore(ch, ref); return node; }
      if (node.parentNode) node.parentNode.removeChild(node);
      const idx = this.childNodes.indexOf(ref);
      if (idx < 0) return this.appendChild(node);
      node.parentNode = this;
      this.childNodes.splice(idx, 0, node);
      layoutDirty = true;
      return node;
    }
    removeChild(node) {
      const idx = this.childNodes.indexOf(node);
      if (idx >= 0) { this.childNodes.splice(idx, 1); node.parentNode = null; layoutDirty = true; }
      return node;
    }
    replaceChild(fresh, old) {
      const idx = this.childNodes.indexOf(old);
      if (idx < 0) return old;
      if (fresh.parentNode) fresh.parentNode.removeChild(fresh);
      fresh.parentNode = this;
      old.parentNode = null;
      this.childNodes[idx] = fresh;
      layoutDirty = true;
      return old;
    }
    remove() { if (this.parentNode) this.parentNode.removeChild(this); }
    get textContent() { return this.childNodes.map((c) => c.textContent).join(""); }
    set textContent(v) {
      for (const c of this.childNodes) c.parentNode = null;
      this.childNodes = [];
      if (v !== "" && v != null) this.appendChild(new TextNode(String(v)));
    }
    get innerHTML() { return this.childNodes.map((c) => c.outerHTML).join(""); }
    set innerHTML(html) {
      const target = this.tagName === "TEMPLATE" ? this.content : this;
      for (const c of target.childNodes) c.parentNode = null;
      target.childNodes = [];
      parseHtmlInto(target, String(html || ""));
    }
    get outerHTML() {
      const tag = this.tagName.toLowerCase();
      let attrs = "";
      for (const [k, v] of this._attrs) attrs += " " + k + '="' + escAttr(v) + '"';
      if (VOID_TAGS.has(this.tagName)) return "<" + tag + attrs + ">";
      return "<" + tag + attrs + ">" + this.innerHTML + "</" + tag + ">";
    }
    addEventListener(type, fn) {
      if (!this._listeners.has(type)) this._listeners.set(type, []);
      this._listeners.get(type).push(fn);
    }
    removeEventListener(type, fn) {
      const ls = this._listeners.get(type);
      if (!ls) return;
      const i = ls.indexOf(fn);
      if (i >= 0) ls.splice(i, 1);
    }
    dispatch(type, ev = {}) {
      const e = {
        type, target: ev.target || this, currentTarget: this, defaultPrevented: false,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() {}, composedPath: () => [ev.target || this], ...ev,
      };
      for (const fn of [...(this._listeners.get(type) || [])]) fn(e);
      return e;
    }
    focus() { doc.activeElement = this; }
    blur() { if (doc.activeElement === this) doc.activeElement = bodyEl; }
    scrollTo(o) {
      if (this === scroller) {
        scrollToLog.push({ top: o?.top, behavior: o?.behavior || "auto" });
      }
      if (o && typeof o.top === "number") {
        this.scrollTop = o.top;
        if (o.behavior === "smooth") {
          setTimeout(() => this.dispatch("scrollend"), 16);
        }
      }
    }
    getAnimations() { return []; }
    getBoundingClientRect() {
      if (layoutDirty) recomputeLayout();
      if (typeof this._rect === "function") return this._rect();
      if (this._rect) return this._rect;
      return { top: 0, bottom: this.clientHeight || 40, left: 0, right: this.clientWidth || 390, width: this.clientWidth || 390, height: this.clientHeight || 40 };
    }
    matches(sel) { return String(sel).split(",").some((p) => matchComplex(this, p.trim(), rootEl)); }
    closest(sel) {
      let cur = this;
      while (cur && cur.nodeType === 1) { if (cur.matches(sel)) return cur; cur = cur.parentElement; }
      return null;
    }
    querySelectorAll(sel) {
      const parts = String(sel).split(",").map((s) => s.trim()).filter(Boolean);
      const out = [];
      const walk = (node) => {
        for (const ch of node.childNodes) {
          if (ch.nodeType !== 1) continue;
          if (parts.some((p) => matchComplex(ch, p, this))) out.push(ch);
          walk(ch);
        }
      };
      walk(this);
      return out;
    }
    querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
  }

  function parseHtmlInto(parent, html) {
    const stack = [parent];
    const re = /<!--[\s\S]*?-->|<\/([a-zA-Z0-9-]+)\s*>|<([a-zA-Z0-9-]+)((?:\s+[^<>]*?)?)\s*(\/?)>|([^<]+)/g;
    let m;
    while ((m = re.exec(html))) {
      const cur = stack[stack.length - 1];
      if (m[5] !== undefined) cur.appendChild(new TextNode(m[5]));
      else if (m[1]) {
        const closeTag = m[1].toUpperCase();
        for (let i = stack.length - 1; i > 0; i--) { if (stack[i].tagName === closeTag) { stack.length = i; break; } }
      } else if (m[2]) {
        const el = new DomNode(m[2]);
        const attrStr = m[3] || "";
        const are = /([a-zA-Z0-9_:-]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>]+)))?/g;
        let am;
        while ((am = are.exec(attrStr))) el.setAttribute(am[1], unescAttr(am[2] ?? am[3] ?? am[4] ?? ""));
        cur.appendChild(el);
        if (!m[4] && !VOID_TAGS.has(el.tagName)) stack.push(el);
      }
    }
  }
  function matchSimple(el, sel) {
    if (!sel) return false;
    sel = sel.replace(/^:scope\s*/, "");
    if (!sel || sel === "*") return true;
    if (sel.includes(":not(")) {
      const m = sel.match(/^(.*?):not\(([^)]+)\)(.*)$/);
      if (m) return matchSimple(el, (m[1] + m[3]).trim() || "*") && !matchSimple(el, m[2].trim());
    }
    let rest = sel;
    const tagM = rest.match(/^([a-zA-Z][a-zA-Z0-9-]*)/);
    if (tagM) { if (el.tagName !== tagM[1].toUpperCase()) return false; rest = rest.slice(tagM[0].length); }
    const idRe = /#([a-zA-Z0-9_-]+)/g;
    let im;
    while ((im = idRe.exec(rest))) if (el.id !== im[1]) return false;
    rest = rest.replace(idRe, "");
    const attrRe = /\[([a-zA-Z0-9_-]+)(?:=(?:"([^"]*)"|'([^']*)'|([^\]]*)))?\]/g;
    let am;
    while ((am = attrRe.exec(rest))) {
      const k = am[1], want = am[2] ?? am[3] ?? am[4];
      if (!el._attrs.has(k)) return false;
      if (want !== undefined && el._attrs.get(k) !== want) return false;
    }
    rest = rest.replace(attrRe, "");
    const clsRe = /\.([a-zA-Z0-9_-]+)/g;
    let cm;
    while ((cm = clsRe.exec(rest))) if (!el._classes.has(cm[1])) return false;
    return true;
  }
  function matchComplex(el, sel, root) {
    const s = sel.trim();
    if (s.startsWith(":scope >")) return el.parentNode === root && matchSimple(el, s.slice(8).trim());
    const toks = s.split(/\s+/).filter(Boolean);
    if (toks.length === 1) return matchSimple(el, toks[0]);
    if (!matchSimple(el, toks[toks.length - 1])) return false;
    let cur = el.parentElement;
    for (let i = toks.length - 2; i >= 0; i--) {
      if (toks[i] === ">") continue;
      let ok = false;
      while (cur) { if (matchSimple(cur, toks[i])) { ok = true; cur = cur.parentElement; break; } cur = cur.parentElement; }
      if (!ok) return false;
    }
    return true;
  }

  const byId = new Map();
  const bySel = new Map();
  const rootEl = new DomNode("HTML");
  const bodyEl = new DomNode("BODY");
  rootEl.appendChild(bodyEl);
  const getEl = (sel) => {
    const m = /^#([a-zA-Z0-9_-]+)$/.exec(sel);
    if (m) {
      const id = m[1];
      if (!byId.has(id)) {
        const tag = id === "super-search-input" ? "INPUT" : (id.endsWith("-input") || id === "input") ? "TEXTAREA" : (id.endsWith("-composer") || id === "composer") ? "FORM" : "DIV";
        const n = new DomNode(tag, id);
        if (id === "super-search-input") n.setAttribute("type", "search");
        byId.set(id, n);
        bodyEl.appendChild(n);
      }
      return byId.get(id);
    }
    if (!bySel.has(sel)) bySel.set(sel, new DomNode("DIV"));
    return bySel.get(sel);
  };

  const appEl = getEl("#app");
  const vCalico = getEl("#v-calico");
  const scroller = new DomNode("DIV");
  scroller.className = "viewer chatbg";
  scroller.clientWidth = 390;
  scroller.clientHeight = 760;
  const superThread = getEl("#super-thread");
  superThread.className = "thread";
  const superWorking = getEl("#super-working");
  superWorking.hidden = true;
  const crewEl = getEl("#crew");
  appEl.appendChild(vCalico);
  vCalico.appendChild(crewEl);
  vCalico.appendChild(scroller);
  scroller.appendChild(superThread);
  scroller.appendChild(superWorking);

  for (const [formSel, inputSel] of [
    ["#super-composer", "#super-input"],
    ["#composer", "#input"],
    ["#x-composer", "#x-input"],
    ["#td-composer", "#td-input"],
  ]) {
    const f = getEl(formSel);
    const ta = getEl(inputSel);
    const sendBtn = new DomNode("BUTTON"); sendBtn.className = "send";
    const filesDiv = new DomNode("DIV"); filesDiv.className = "files";
    const attachBtn = new DomNode("BUTTON"); attachBtn.className = "attach";
    const fileIn = new DomNode("INPUT"); fileIn.setAttribute("type", "file");
    f.append(ta, sendBtn, filesDiv, attachBtn, fileIn);
  }
  getEl("#super-jump").appendChild(getEl("#super-jump-badge"));
  for (const id of ["#login", "#super-jump", "#super-jump-badge", "#file-view", "#thread-drawer", "#worker-drawer", "#super-search"]) {
    getEl(id).hidden = true;
  }
  getEl("#notes-pane").classList.add("is-hidden");

  const scTop = () => HEADER_H + curVTop;
  scroller._rect = () => ({ top: scTop(), bottom: scTop() + scroller.clientHeight, left: 0, right: scroller.clientWidth, width: scroller.clientWidth, height: scroller.clientHeight });
  superThread._rect = () => ({ top: scTop() - scroller.scrollTop, bottom: scTop() + superThread.offsetHeight - scroller.scrollTop, left: 16, right: 374, width: 358, height: superThread.offsetHeight });

  // Per-entry height overrides for tall parents / growing images.
  const entryHeightOverrides = new Map();
  let defaultMsgHeight = 76;

  function layoutInPlaceReceipts(wrap, startY, leftX, widthPx) {
    let ry = startY;
    const btns = wrap.querySelectorAll(".inplace-receipt");
    for (const btn of btns) {
      const bh = btn._boxH > 0 ? btn._boxH : 34;
      const by = ry;
      btn._rect = () => ({ top: scTop() + by - scroller.scrollTop, bottom: scTop() + by + bh - scroller.scrollTop, left: leftX, right: leftX + widthPx, width: widthPx, height: bh });
      btn.offsetHeight = bh;
      ry += bh + 6;
    }
    const wrapH = Math.max(0, ry - startY);
    wrap._rect = () => ({ top: scTop() + startY - scroller.scrollTop, bottom: scTop() + startY + wrapH - scroller.scrollTop, left: leftX, right: leftX + widthPx, width: widthPx, height: wrapH });
    wrap.offsetHeight = wrapH;
    return wrapH;
  }

  function recomputeLayout() {
    layoutDirty = false;
    let y = 16;
    for (const row of superThread.children) {
      if (row.hidden) continue;
      if (row.classList.contains("time-sep") || row.classList.contains("day-sep")) {
        const ry = y, rh = 24;
        row._rect = () => ({ top: scTop() + ry - scroller.scrollTop, bottom: scTop() + ry + rh - scroller.scrollTop, left: 16, right: 374, width: 358, height: rh });
        row.offsetHeight = rh;
        y += rh + 12;
        continue;
      }
      const rowY = y;
      let innerY = y;
      if (row.classList.contains("mine")) {
        const msg = row.querySelector(".msg.user");
        const eid = msg?.getAttribute("data-id") || "";
        const baseH = entryHeightOverrides.get(eid) || (msg?._boxH > 0 ? msg._boxH : defaultMsgHeight);
        if (msg) {
          const my = innerY;
          msg._rect = () => ({ top: scTop() + my - scroller.scrollTop, bottom: scTop() + my + baseH - scroller.scrollTop, left: 60, right: 374, width: 314, height: baseH });
          msg.offsetHeight = baseH;
          innerY += baseH + 8;
        }
        const ipWrap = row.querySelector(":scope > .inplace-receipts");
        if (ipWrap) {
          const wh = layoutInPlaceReceipts(ipWrap, innerY, 60, 314);
          innerY += wh + 4;
        }
      } else if (row.classList.contains("say")) {
        const msg = row.querySelector(".msg.assistant");
        const eid = msg?.getAttribute("data-id") || "";
        const msgStartY = innerY;
        const bodyH = entryHeightOverrides.get(eid) || (msg?._boxH > 0 ? msg._boxH : defaultMsgHeight);
        innerY += bodyH;
        const ipWrap = msg?.querySelector(":scope > .inplace-receipts");
        if (ipWrap) {
          innerY += 8;
          const wh = layoutInPlaceReceipts(ipWrap, innerY, 50, 324);
          innerY += wh;
        }
        const msgH = Math.max(40, innerY - msgStartY);
        if (msg) {
          msg._rect = () => ({ top: scTop() + msgStartY - scroller.scrollTop, bottom: scTop() + msgStartY + msgH - scroller.scrollTop, left: 50, right: 374, width: 324, height: msgH });
          msg.offsetHeight = msgH;
        }
      } else {
        const rh = row._boxH > 0 ? row._boxH : 44;
        innerY = rowY + rh;
      }
      const rowH = Math.max(24, innerY - rowY);
      row._rect = () => ({ top: scTop() + rowY - scroller.scrollTop, bottom: scTop() + rowY + rowH - scroller.scrollTop, left: 16, right: 374, width: 358, height: rowH });
      row.offsetHeight = rowH;
      y = rowY + rowH + 16;
    }
    superThread.offsetHeight = Math.max(760, y + 20);
    scroller._scrollHeight = Math.max(scroller.clientHeight, superThread.offsetHeight);
  }

  for (const fnName of ["appendChild", "insertBefore", "removeChild", "replaceChild"]) {
    const orig = DomNode.prototype[fnName];
    superThread[fnName] = function(...args) {
      const r = orig.apply(this, args);
      recomputeLayout();
      return r;
    };
  }

  function fireContentResize() {
    recomputeLayout();
    for (const ro of resizeObservers) {
      if (ro.targets.has(superThread) || ro.targets.has(scroller)) {
        ro.cb([{ target: superThread, contentRect: { width: 358, height: superThread.offsetHeight } }]);
      }
    }
  }

  const visualViewport = {
    width: 390,
    height: 844,
    offsetTop: 0,
    offsetLeft: 0,
    scale: 1,
    addEventListener(type, fn) {
      if (!vvListeners.has(type)) vvListeners.set(type, []);
      vvListeners.get(type).push(fn);
    },
    removeEventListener(type, fn) {
      const ls = vvListeners.get(type);
      if (!ls) return;
      const i = ls.indexOf(fn);
      if (i >= 0) ls.splice(i, 1);
    },
    dispatch(type) {
      for (const fn of [...(vvListeners.get(type) || [])]) fn({ type, target: visualViewport });
    },
  };

  const doc = {
    documentElement: rootEl,
    body: bodyEl,
    hidden: false,
    activeElement: bodyEl,
    hasFocus: () => true,
    createElement: (tag) => new DomNode(tag),
    createDocumentFragment: () => new DomNode("#fragment"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => {
      if (sel === "dialog[open]") return null;
      if (sel.startsWith("#") && !sel.includes(" ") && !sel.includes(".")) return getEl(sel);
      const hit = rootEl.querySelector(sel);
      if (hit) return hit;
      if (sel.includes(".msg[data-id") || sel.includes(".event[data-id") || sel.includes(".msg-worker-row[data-id")) return null;
      return getEl(sel);
    },
    querySelectorAll: (sel) => rootEl.querySelectorAll(sel),
    elementsFromPoint: () => [],
    addEventListener(type, fn) {
      if (!docListeners.has(type)) docListeners.set(type, []);
      docListeners.get(type).push(fn);
    },
    removeEventListener(type, fn) {
      const ls = docListeners.get(type);
      if (!ls) return;
      const i = ls.indexOf(fn);
      if (i >= 0) ls.splice(i, 1);
    },
    dispatch(type, ev = {}) {
      const e = {
        type, target: ev.target || bodyEl, defaultPrevented: false,
        preventDefault() { this.defaultPrevented = true; },
        stopPropagation() {}, composedPath: () => [ev.target || bodyEl], ...ev,
      };
      for (const fn of [...(docListeners.get(type) || [])]) fn(e);
      return e;
    },
  };

  class FakeES {
    constructor(url) { this.url = url; this.readyState = 1; this.ls = {}; }
    addEventListener(t, fn) { (this.ls[t] ||= []).push(fn); }
    close() { this.readyState = 2; }
  }
  FakeES.CLOSED = 2;
  FakeES.OPEN = 1;

  const ctx = {
    console: { log() {}, info() {}, warn() {}, error() {} },
    document: doc,
    window: null,
    visualViewport,
    scrollX: 0,
    scrollY: 0,
    scrollTo(x, y) { ctx.scrollX = x || 0; ctx.scrollY = y || 0; },
    location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1:7788", hostname: "127.0.0.1" },
    history: { state: {}, replaceState() {}, pushState() {}, back() {} },
    navigator: { language: "zh-CN", languages: ["zh-CN"], userAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148 Safari/604.1", platform: "iPhone" },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    innerWidth: 390,
    innerHeight: 844,
    matchMedia: (q) => ({
      matches: /hover:\s*none|pointer:\s*coarse|max-width:\s*760px|max-width:\s*1000px/.test(q),
      addEventListener() {},
    }),
    requestAnimationFrame: (fn) => {
      const id = rafSeq++;
      rafQueue.push({ id, fn, canceled: false });
      return id;
    },
    cancelAnimationFrame: (id) => {
      for (const it of rafQueue) if (it.id === id) it.canceled = true;
    },
    setTimeout: (fn, ms = 0) => {
      const id = ++timerSeq;
      timers.set(id, { fn, at: nowMs + Math.max(0, Number(ms) || 0) });
      return id;
    },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0,
    clearInterval() {},
    addEventListener(type, fn) {
      if (!winListeners.has(type)) winListeners.set(type, []);
      winListeners.get(type).push(fn);
    },
    removeEventListener(type, fn) {
      const ls = winListeners.get(type);
      if (!ls) return;
      const i = ls.indexOf(fn);
      if (i >= 0) ls.splice(i, 1);
    },
    dispatchEvent() { return true; },
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    Blob: class { constructor(p, o) { this.parts = p; this.type = o?.type; } },
    URL: { createObjectURL: () => "blob:test-img", revokeObjectURL() {} },
    URLSearchParams, TextEncoder, TextDecoder, AbortController,
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    ResizeObserver: class {
      constructor(cb) { this.cb = cb; this.targets = new Set(); resizeObservers.push(this); }
      observe(t) { this.targets.add(t); }
      disconnect() { this.targets.clear(); }
    },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    EventSource: FakeES,
    fetch: async (url, init = {}) => {
      if (fetchHandler) return fetchHandler(String(url), init);
      const def = { ok: true, agents: [], shells: [], workspaces: [], panes: [], machines: [], hubs: [], entries: [], inplace_entries: [], more: false };
      return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => def, text: async () => JSON.stringify(def) };
    },
    Date: class MockDate extends Date {
      constructor(...args) { super(...(args.length ? args : [1795800000000 + nowMs])); }
      static now() { return 1795800000000 + nowMs; }
    },
    Math, Map, Set, WeakMap, Array, Object, String, Number, Boolean, RegExp, JSON, Promise, Error, TypeError, Uint8Array, Intl,
    performance: { now: () => nowMs },
    encodeURIComponent, decodeURIComponent,
    CSS: { escape: (s) => String(s).replace(/([^\w-])/g, "\\$1"), supports: () => false },
    Element: DomNode,
    HTMLElement: { prototype: {} },
    HTMLDialogElement: { prototype: {} },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "i18n.js" });
  vm.runInContext(cacheSrc, ctx, { filename: "cache.js" });

  const hook = [
    "window.__SJ = {",
    "  setView: (v) => { view = v; },",
    "  setBooted: (b) => { booted = !!b; },",
    "  setSup: (s, o) => { sup = normSup(s, o); },",
    "  renderSuper: (o) => renderSuper(o),",
    "  jumpToEntry: (id, o) => jumpToEntry(id, o),",
    "  getActiveJump: () => activeJump,",
    "  getAnchorWin: () => anchorWin,",
    "  getProgExpect: () => calicoProgScrollExpect,",
    "  noteProgPos: (sc, atBottom) => noteCalicoProgScrollPos(sc, atBottom),",
    "  prepareForJump: (o) => ScrollController.prepareForJump(o),",
    "  hasPendingJumpRichNear: (el) => hasPendingJumpRichNear(el),",
    "  setVH: () => setVH(),",
    "  forceResetStuckViewport: (o) => forceResetStuckViewport(o),",
    "  getViewportDebug: () => ({ lastVHNum, lastFH, lastKI, vvTransitioning, kbBlurResetTimer, kbBlurFollowupTimer, staleVVUntilNextFocus }),",
    "  resetAll: () => {",
    "    cancelActiveJump();",
    "    cancelKbBlurWatchdogs();",
    "    cancelUnfocusedViewportHeal();",
    "    older = []; olderMore = null; anchorWin = null; tdEntries = [];",
    "    sup = { router: { status: 'idle', alive: true }, entries: [], workers: [], pending: [], pinned: [], topics: [] };",
    "    readCursorId = ''; serverReadCursorId = ''; sessionUnreadMarkerId = ''; unreadAnchorApplied = true;",
    "    hydratedFromCache = false; liveSuperSynced = true; userScrolledSinceCacheHydrate = false; cachedUnreadFirstId = '';",
    "    activeThreadRoot = null; activeWorkerKey = null; activeCalicoRestore = null; calicoProgScrollExpect = null;",
    "    flashEntry = { id: '', sourceId: '', until: 0 }; clearJumpFlashes(); calicoScrolling = false; programmaticScrollUntil = 0;",
    "    vvTransitioning = false; staleVVUntilNextFocus = false; lastBlurAt = 0; lastKI = 0; lastKT = 0;",
    "    cancelInitialAnchor(); stickyRenderedQuotes.clear(); invalidateEntryCaches(); superBodyKey = ''; superSig = '';",
    "    const box = $('#super-thread'); box._calicoNodes = null; while (box.firstChild) box.removeChild(box.firstChild);",
    "  },",
    "};",
  ].join("\n");
  const marker = "  boot();\n})();";
  assert.ok(appSrc.includes(marker), label + ": expected boot() tail");
  vm.runInContext(appSrc.replace(marker, hook + "\n})();"), ctx, { filename: label });

  const T = ctx.window.__SJ;
  T.setBooted(true);
  T.setView("calico");

  const mkAt = (i) => new Date(1795790000000 + i * 2000).toISOString();
  const mkEntry = (i, role, text, extra = {}) => ({ id: "e" + i, role, text, at: mkAt(i), ...extra });
  const drainMicrotasks = async (n = 6) => {
    for (let i = 0; i < n; i++) await Promise.resolve();
  };
  const flushRAF = () => {
    const q = rafQueue.splice(0);
    for (const it of q) if (!it.canceled) it.fn(nowMs);
  };
  const stepTo = async (targetMs) => {
    while (true) {
      let nextId = null, nextAt = Infinity;
      for (const [id, t] of timers.entries()) {
        if (t.at <= targetMs && t.at < nextAt) { nextAt = t.at; nextId = id; }
      }
      if (nextId === null) break;
      const t = timers.get(nextId);
      timers.delete(nextId);
      nowMs = Math.max(nowMs, t.at);
      t.fn();
      await drainMicrotasks(4);
      flushRAF();
      await drainMicrotasks(4);
    }
    nowMs = Math.max(nowMs, targetMs);
    flushRAF();
    await drainMicrotasks(4);
  };
  const centerDelta = (el) => {
    recomputeLayout();
    const sr = scroller.getBoundingClientRect();
    const mr = el.getBoundingClientRect();
    return (mr.top + mr.height / 2) - (sr.top + scroller.clientHeight / 2);
  };

  return (async () => {
    // ═══════════════════════════════════════════════════════════════════════
    // Case 1: Cross-window in_place receipt fidelity (dedup across allEntries +
    //         knownEntries + anchorWin.inPlaceEntries) + tall-parent sub-receipt
    //         visible/centered alignment + .flash (Calico & user parents).
    // ═══════════════════════════════════════════════════════════════════════
    {
      T.resetAll();
      entryHeightOverrides.clear();
      defaultMsgHeight = 76;
      visualViewport.height = 844;
      visualViewport.offsetTop = 0;
      ctx.innerHeight = 844;
      T.setVH();
      // scroller.clientHeight = 760

      // Live tail only has e501..e540, plus one in_place reply e520 pointing back to e10.
      const tailEntries = [];
      for (let i = 501; i <= 540; i++) {
        tailEntries.push(mkEntry(i, i % 2 === 0 ? "calico" : "user", "最新消息 #" + i));
      }
      const liveInPlace520 = mkEntry(520, "user", "实时窗口里的回执", {
        in_place: true,
        re: { entry: "e10", who: "Calico", text: "超长父消息 #10" },
      });
      tailEntries[19] = liveInPlace520;
      T.setSup({ router: { status: "idle", alive: true }, entries: tailEntries, earlier: true, workers: [], pending: [], pinned: [] });
      T.renderSuper({ force: true });

      const oldWinEntries = [];
      for (let i = 1; i <= 30; i++) {
        oldWinEntries.push(mkEntry(i, i % 2 === 0 ? "calico" : "user", i === 10 ? "超长父消息 #10" : ("旧历史 #" + i)));
      }
      const offWinInPlace350 = mkEntry(350, "user", "远端跨窗口回执 350", {
        in_place: true,
        re: { entry: "e10", who: "Calico", text: "超长父消息 #10" },
      });
      const offWinUserChild355 = mkEntry(355, "user", "回复高用户消息 e11", {
        in_place: true,
        re: { entry: "e11", who: "你", text: "旧历史 #11" },
      });
      const offWinShortChild360 = mkEntry(360, "user", "回复短父消息 e12", {
        in_place: true,
        re: { entry: "e12", who: "Calico", text: "旧历史 #12" },
      });

      // Make Calico e10 (1100px) and User e11 (920px) taller than available viewport (760 - 72 = 688px).
      entryHeightOverrides.set("e10", 1100);
      entryHeightOverrides.set("e11", 920);

      let anchorFetches = 0;
      fetchHandler = async (url) => {
        if (url.startsWith("/api/super/earlier?anchor=")) {
          anchorFetches++;
          const payload = {
            entries: oldWinEntries,
            // Include BOTH e350 (off-window) and e520 (also in live tail) to verify dedup by id!
            inplace_entries: [offWinInPlace350, offWinUserChild355, offWinShortChild360, liveInPlace520],
            has_older: false,
            has_newer: true,
            more: false,
            oldest_id: "e1",
            newest_id: "e30",
          };
          return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => payload, text: async () => JSON.stringify(payload) };
        }
        return { ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => "{}" };
      };

      const p1 = T.jumpToEntry("e350", { sourceId: "e350", targetId: "e10" });
      await drainMicrotasks(8);
      flushRAF();
      await p1;
      await stepTo(nowMs + 700);

      assert.equal(anchorFetches, 1, label + " [1]: fetched anchor window for e10");
      assert.equal(T.getAnchorWin()?.inPlaceEntries?.length, 4, label + " [1]: anchorWin.inPlaceEntries persisted");
      const msg10 = superThread.querySelector('.msg.assistant[data-id="e10"]');
      assert.ok(msg10, label + " [1]: parent e10 rendered in anchor window");
      const sub350 = msg10.querySelector('.inplace-receipt[data-focus-msg="e350"]');
      const sub520All = msg10.querySelectorAll('.inplace-receipt[data-focus-msg="e520"]');
      assert.ok(sub350, label + " [1]: off-window in_place receipt e350 rendered inside e10");
      assert.equal(sub520All.length, 1, label + " [1]: duplicate in_place receipt e520 deduplicated across knownEntries & anchorWin.inPlaceEntries");
      assert.equal(msg10.classList.contains("flash"), true, label + " [1]: parent e10 received .flash");
      assert.equal(sub350.classList.contains("flash"), true, label + " [1]: child receipt e350 received .flash");

      recomputeLayout();
      const sr = scroller.getBoundingClientRect();
      const subR = sub350.getBoundingClientRect();
      assert.ok(subR.top >= sr.top + 24 && subR.bottom <= sr.bottom - 48,
        label + " [1]: tall parent sub-receipt e350 completely visible inside safe viewport (sub=[" + subR.top + "," + subR.bottom + "], sr=[" + sr.top + "," + sr.bottom + "])");
      assert.ok(Math.abs(centerDelta(sub350)) <= 2,
        label + " [1]: tall parent sub-receipt e350 centered within <= 2px (delta=" + centerDelta(sub350) + ")");

      // User tall parent (e11) whose .inplace-receipt sits as sibling inside .mine
      const p1u = T.jumpToEntry("e355", { sourceId: "e355", targetId: "e11" });
      await drainMicrotasks(8);
      await stepTo(nowMs + 60);
      await p1u;
      await stepTo(nowMs + 400);
      const msg11 = superThread.querySelector('.msg.user[data-id="e11"]');
      const sub355 = msg11.closest(".mine").querySelector('.inplace-receipt[data-focus-msg="e355"]');
      assert.ok(sub355, label + " [1-user]: sibling in_place receipt e355 rendered inside .mine");
      assert.equal(sub355.classList.contains("flash"), true, label + " [1-user]: user parent sub-receipt e355 received .flash");
      assert.ok(Math.abs(centerDelta(sub355)) <= 2,
        label + " [1-user]: tall user parent sub-receipt e355 centered within <= 2px (delta=" + centerDelta(sub355) + ")");

      // Short parent (e12, 76px) keeps parent centered while child receipt stays fully visible & flashed
      const p1s = T.jumpToEntry("e360", { sourceId: "e360", targetId: "e12" });
      await drainMicrotasks(8);
      await stepTo(nowMs + 60);
      await p1s;
      await stepTo(nowMs + 400);
      const msg12 = superThread.querySelector('.msg.assistant[data-id="e12"]');
      const sub360 = msg12.querySelector('.inplace-receipt[data-focus-msg="e360"]');
      assert.equal(sub360.classList.contains("flash"), true, label + " [1-short]: short parent sub-receipt e360 received .flash");
      assert.ok(Math.abs(centerDelta(msg12)) <= 2,
        label + " [1-short]: short parent e12 remains centered (delta=" + centerDelta(msg12) + ")");
    }

    // ═══════════════════════════════════════════════════════════════════════
    // Case 2: iOS 18-frame keyboard dismiss animation + above-target image
    //         loading does NOT trip premature circuit-break; final |centerDelta| <= 2px.
    //         Also verifies Fix 4 expanded hasPendingJumpRichNear coverage.
    // ═══════════════════════════════════════════════════════════════════════
    {
      T.resetAll();
      entryHeightOverrides.clear();
      defaultMsgHeight = 76;
      ctx.innerHeight = 844;
      visualViewport.height = 844;
      visualViewport.offsetTop = 0;
      T.setVH();

      const entries = [];
      for (let i = 1; i <= 50; i++) {
        entries.push(mkEntry(i, i % 2 === 0 ? "calico" : "user", "对话消息 #" + i));
      }
      T.setSup({ router: { status: "idle", alive: true }, entries, workers: [], pending: [], pinned: [] });
      T.renderSuper({ force: true });
      recomputeLayout();

      // Inject a pending <img src="..."> (complete === false) 18 siblings above target e40 (beyond old 9-sibling limit!).
      const msg22 = superThread.querySelector('.msg[data-id="e22"]');
      const pendingImg = doc.createElement("img");
      pendingImg.setAttribute("src", "/api/files/hero.png");
      pendingImg.complete = false;
      msg22.appendChild(pendingImg);

      const msg40 = superThread.querySelector('.msg[data-id="e40"]');
      assert.equal(T.hasPendingJumpRichNear(msg40), true, label + " [4]: detects pending img[src] complete===false 18 siblings above target");

      // Open keyboard on search input: shrink visualViewport to 484px with offsetTop=60
      const searchInp = getEl("#super-search-input");
      searchInp.focus();
      doc.dispatch("focusin", { target: searchInp });
      visualViewport.height = 484;
      visualViewport.offsetTop = 60;
      T.setVH();
      recomputeLayout();
      assert.equal(scroller.clientHeight, 400, label + " [2]: keyboard open shrank scroller to 400px");

      // Blur search input (arms 380ms & 750ms watchdogs) and jump to e40 with expectKbDismiss:true
      searchInp.blur();
      doc.dispatch("focusout", { target: searchInp });
      const jumpP = T.jumpToEntry("e40", { sourceId: "e40", targetId: "e40", expectKbDismiss: true });
      await drainMicrotasks(6);
      flushRAF();
      await jumpP;
      assert.ok(T.getActiveJump(), label + " [2]: activeJump entered settling phase");

      // Simulate 18-frame iOS keyboard dismiss animation (+20px/frame, offsetTop 60->0)
      for (let frame = 1; frame <= 18; frame++) {
        nowMs += 16;
        visualViewport.height = 484 + frame * 20; // reaches 844 at frame 18
        visualViewport.offsetTop = Math.max(0, Math.round(60 * (1 - frame / 18)));
        visualViewport.dispatch("resize");
        visualViewport.dispatch("scroll");
        flushRAF();
        await drainMicrotasks(2);
        flushRAF();
        // Frame 9 (mid-animation): image 18 siblings above loads and grows e22 by +280px (opposite scroll sign!)
        if (frame === 9) {
          pendingImg.complete = true;
          entryHeightOverrides.set("e22", 76 + 280);
          recomputeLayout();
          superThread.dispatch("load", { target: pendingImg });
          fireContentResize();
          flushRAF();
        }
        assert.ok(T.getActiveJump(), label + " [2]: did NOT prematurely circuit-break at frame " + frame);
        assert.ok(T.getActiveJump().corrCount < 6, label + " [2]: viewportChanged frames did not burn corrCount (got " + T.getActiveJump().corrCount + ")");
      }

      // Advance past kbBlurFollowupTimer (750ms) and minQuietMs (520ms)
      await stepTo(nowMs + 1500);
      assert.equal(T.getActiveJump(), null, label + " [2]: activeJump settled cleanly after keyboard dismiss + image load");
      assert.equal(scroller.clientHeight, 760, label + " [2]: viewport fully restored to 760px");
      const delta2 = centerDelta(msg40);
      assert.ok(Math.abs(delta2) <= 2, label + " [2]: final |centerDelta| <= 2px after 18-frame iOS dismiss + above image growth (got " + delta2 + ")");

      // Verify remaining Fix 4 selectors & >=1200px coverage rule:
      // 4a) .rv-html-card.is-pending at 20 siblings above
      const msg20 = superThread.querySelector('.msg[data-id="e20"]');
      const htmlCard = doc.createElement("section");
      htmlCard.className = "rv-card rv-html-card is-pending";
      msg20.appendChild(htmlCard);
      assert.equal(T.hasPendingJumpRichNear(msg40), true, label + " [4a]: detects .rv-html-card.is-pending 20 siblings above");
      htmlCard.classList.remove("is-pending");
      assert.equal(T.hasPendingJumpRichNear(msg40), false, label + " [4a]: cleared once .is-pending removed");

      // 4b) .att-video-card:not(.is-ready) at 22 siblings above
      const msg18 = superThread.querySelector('.msg[data-id="e18"]');
      const vidCard = doc.createElement("figure");
      vidCard.className = "att-video-card";
      msg18.appendChild(vidCard);
      assert.equal(T.hasPendingJumpRichNear(msg40), true, label + " [4b]: detects .att-video-card:not(.is-ready) 22 siblings above");
      vidCard.classList.add("is-ready");
      assert.equal(T.hasPendingJumpRichNear(msg40), false, label + " [4b]: cleared once .is-ready added");

      // 4c) >= 1200px cumulative height coverage past 24 short siblings (28 short siblings * 30px = 840px < 1200px)
      defaultMsgHeight = 30;
      entryHeightOverrides.clear();
      recomputeLayout();
      const msg12Short = superThread.querySelector('.msg[data-id="e12"]'); // 28 siblings above e40
      const shortImg = doc.createElement("img");
      shortImg.setAttribute("src", "/api/files/short.png");
      shortImg.complete = false;
      msg12Short.appendChild(shortImg);
      assert.equal(T.hasPendingJumpRichNear(msg40), true, label + " [4c]: scans beyond 24 short siblings to cover >= 1200px above target");
      shortImg.complete = true;
      assert.equal(T.hasPendingJumpRichNear(msg40), false, label + " [4c]: returns false once img.complete === true");
      defaultMsgHeight = 76;
    }

    // ═══════════════════════════════════════════════════════════════════════
    // Case 3: iOS PWA silent stuck keyboard (0 visualViewport events) +
    //         750ms forceResetStuckViewport automatic recalibration.
    // ═══════════════════════════════════════════════════════════════════════
    {
      T.resetAll();
      entryHeightOverrides.clear();
      defaultMsgHeight = 76;
      ctx.innerHeight = 844;
      visualViewport.height = 844;
      visualViewport.offsetTop = 0;
      T.setVH();

      const entries = [];
      for (let i = 1; i <= 50; i++) {
        entries.push(mkEntry(i, i % 2 === 0 ? "calico" : "user", "PWA 消息 #" + i));
      }
      T.setSup({ router: { status: "idle", alive: true }, entries, workers: [], pending: [], pinned: [] });
      T.renderSuper({ force: true });
      recomputeLayout();

      // Keyboard open: shrink viewport to 484px, offsetTop=40
      const searchInp = getEl("#super-search-input");
      searchInp.focus();
      doc.dispatch("focusin", { target: searchInp });
      visualViewport.height = 484;
      visualViewport.offsetTop = 40;
      T.setVH();
      recomputeLayout();
      assert.equal(scroller.clientHeight, 400, label + " [3]: keyboard shrank scroller to 400px");

      // Blur search input -> schedules 380ms & 750ms forceResetStuckViewport watchdogs.
      // Simulate iOS PWA silent stuck keyboard: ZERO visualViewport events fire,
      // AND keep focus stuck on a transient input past the 380ms watchdog so only
      // the 750ms followup watchdog heals the stuck viewport.
      searchInp.blur();
      doc.dispatch("focusout", { target: searchInp });
      const jumpStart = nowMs;
      const jumpP = T.jumpToEntry("e35", { sourceId: "e35", targetId: "e35", expectKbDismiss: true });
      await drainMicrotasks(6);
      flushRAF();
      await jumpP;

      // Keep activeElement momentarily editable across t=380ms (simulating delayed blur settle)
      // so 380ms watchdog returns early, then clear focus before 750ms followup watchdog.
      doc.activeElement = searchInp;
      await stepTo(jumpStart + 420);
      doc.activeElement = bodyEl;
      assert.equal(scroller.clientHeight, 400, label + " [3]: viewport still stuck at 400px before 750ms followup");

      // Even past minQuietMs (520ms -> t=600ms), activeJump MUST stay alive waiting for kbBlurFollowupTimer!
      await stepTo(jumpStart + 600);
      assert.ok(T.getActiveJump(), label + " [3]: activeJump stays alive past minQuietMs=520ms while kbBlurFollowupTimer is pending");
      assert.equal(scroller.clientHeight, 400, label + " [3]: still stuck at 400px at t=600ms");

      // Cross t=750ms: kbBlurFollowupTimer fires forceResetStuckViewport() -> heals #app to 844px
      // and calls activeJump.scheduleRecheck() -> next rAF recalibrates scrollTop!
      await stepTo(jumpStart + 760);
      assert.equal(scroller.clientHeight, 760, label + " [3]: 750ms forceResetStuckViewport restored scroller to 760px");
      assert.equal(T.getViewportDebug().staleVVUntilNextFocus, true, label + " [3]: marked stale visualViewport until next focus");
      const msg35 = superThread.querySelector('.msg[data-id="e35"]');
      assert.ok(Math.abs(centerDelta(msg35)) <= 2,
        label + " [3]: immediately recalibrated to |centerDelta| <= 2px after 750ms heal (got " + centerDelta(msg35) + ")");

      // Advance past 520ms post-heal quiet window -> activeJump finishes cleanly (no hang to 2600ms!)
      await stepTo(jumpStart + 1350);
      assert.equal(T.getActiveJump(), null, label + " [3]: activeJump finished cleanly after 750ms heal + quiet window");
      assert.ok(Math.abs(centerDelta(msg35)) <= 2,
        label + " [3]: final |centerDelta| <= 2px after settle (got " + centerDelta(msg35) + ")");
    }

    // ═══════════════════════════════════════════════════════════════════════
    // Case 4: Same-window expectKbDismiss:true takes direct jump (zero smooth
    //         race), prepareForJump clears stale calicoProgScrollExpect, and
    //         scrollTop writes sync noteCalicoProgScrollPos(sc, false).
    // ═══════════════════════════════════════════════════════════════════════
    {
      T.resetAll();
      entryHeightOverrides.clear();
      defaultMsgHeight = 76;
      ctx.innerHeight = 844;
      visualViewport.height = 844;
      visualViewport.offsetTop = 0;
      T.setVH();

      const entries = [];
      for (let i = 1; i <= 40; i++) {
        entries.push(mkEntry(i, i % 2 === 0 ? "calico" : "user", "同窗消息 #" + i));
      }
      T.setSup({ router: { status: "idle", alive: true }, entries, workers: [], pending: [], pinned: [] });
      T.renderSuper({ force: true });
      recomputeLayout();

      // Seed stale bottom programmatic scroll expectation
      scroller.scrollTop = scroller.scrollHeight;
      T.noteProgPos(scroller, true);
      assert.equal(T.getProgExpect()?.atBottom, true, label + " [4]: stale bottom prog expectation seeded");

      // Verify prepareForJump clears stale calicoProgScrollExpect
      T.prepareForJump({ flushParked: true });
      assert.equal(T.getProgExpect(), null, label + " [4]: ScrollController.prepareForJump clears calicoProgScrollExpect");

      // Re-seed stale expectation and run same-window jump with expectKbDismiss:true (distance < smooth cap!)
      T.noteProgPos(scroller, true);
      scrollToLog.length = 0;
      const pDirect = T.jumpToEntry("e34", { sourceId: "e34", targetId: "e34", expectKbDismiss: true });
      await drainMicrotasks(6);
      flushRAF();
      await pDirect;

      assert.ok(scrollToLog.length >= 1, label + " [4a]: direct jump issued scrollTo");
      assert.equal(scrollToLog.some((c) => c.behavior === "smooth"), false,
        label + " [4a]: same-window expectKbDismiss:true MUST NOT use smooth scroll (calls=" + JSON.stringify(scrollToLog) + ")");
      const expAfter = T.getProgExpect();
      assert.ok(expAfter && expAfter.atBottom === false && Math.abs(expAfter.top - scroller.scrollTop) <= 1,
        label + " [4a]: noteCalicoProgScrollPos(sc, false) synced expectation to scrollTop=" + scroller.scrollTop + " (got " + JSON.stringify(expAfter) + ")");
      const msg34 = superThread.querySelector('.msg[data-id="e34"]');
      assert.ok(Math.abs(centerDelta(msg34)) <= 2,
        label + " [4a]: same-window expectKbDismiss:true landed within <= 2px (got " + centerDelta(msg34) + ")");
      assert.equal(msg34.classList.contains("flash"), true, label + " [4a]: e34 received .flash");
      await stepTo(nowMs + 1000);

      // Control check: non-keyboard same-window jump within smooth range still uses smooth scroll
      scrollToLog.length = 0;
      const pSmooth = T.jumpToEntry("e28", { sourceId: "e28", targetId: "e28", expectKbDismiss: false });
      await drainMicrotasks(6);
      await stepTo(nowMs + 100);
      await pSmooth;
      assert.equal(scrollToLog.some((c) => c.behavior === "smooth"), true,
        label + " [4b]: non-keyboard same-window jump retains smooth scroll behavior");
      await stepTo(nowMs + 800);
    }
  })();
}

(async () => {
  {
    const tgt = { label: "web/app.js", file: path.join(rootDir, "web", "app.js") };
    await runSuite(tgt.label, bundle.readWebAsset(tgt.file));
  }
  console.log("OK: all search jump offset regression tests passed");
  process.exit(0);
})().catch((err) => {
  console.error(err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, script, rootDir)
	if err != nil {
		t.Fatalf("search jump offset regression JS test failed: %v\n%s", err, strings.TrimSpace(string(out)))
	}
	if !strings.Contains(string(out), "OK: all search jump offset regression tests passed") {
		t.Fatalf("unexpected node output:\n%s", string(out))
	}
}
