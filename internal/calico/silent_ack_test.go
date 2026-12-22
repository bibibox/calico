package calico

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestRouterSilentAckSignalsAndPersistence(t *testing.T) {
	ctx := context.Background()

	t.Run("human chat message settled cleanly without reply marks entry SilentAck, persists across SQLite reload, and emits router silent_ack", func(t *testing.T) {
		srv, sp, _, _ := newRouterAckTestEnv(t, "claude", "idle", "❯ \n", true)
		base := time.Now().Add(-10 * time.Second)

		sp.mu.Lock()
		eUser := sp.addEntryLocked("user", mainThread, "好的知道了，不用回复", "", "")
		eUser.At = base
		tUser := sp.ingestLocked("chat", mainThread, "you", eUser.Text, "", "", eUser.ID)
		tUser.At = base
		tUser.Status = "delivered"
		sp.routerAskedAt = base.Add(2 * time.Second)
		sp.routerAskedChat = true
		sp.routerTurnTriggers = []string{tUser.ID}
		sp.routerTurnDeliverAfter = map[string]int64{tUser.ID: idNum(eUser.ID)}
		sp.routerPendingAck = nil
		sp.mu.Unlock()

		sp.routerSettled(ctx, "r1:p1")

		liveIdle := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "idle"},
		}
		v := srv.superStateWithLive(liveIdle)
		if v.Router.SilentAck == nil || v.Router.SilentAck.Seq != 1 {
			t.Fatalf("Router.SilentAck = %+v, want seq=1", v.Router.SilentAck)
		}
		if len(v.Router.SilentAck.Entries) != 1 || v.Router.SilentAck.Entries[0] != eUser.ID {
			t.Fatalf("Router.SilentAck.Entries = %v, want [%s]", v.Router.SilentAck.Entries, eUser.ID)
		}

		sp.mu.Lock()
		if !eUser.SilentAck {
			sp.mu.Unlock()
			t.Fatalf("expected eUser.SilentAck = true")
		}
		db := sp.db
		dir := sp.dir
		sp.mu.Unlock()
		sp.flush()

		reloaded, err := loadState(db, dir)
		if err != nil {
			t.Fatalf("loadState: %v", err)
		}
		var found *Entry
		for _, e := range reloaded.Entries {
			if e != nil && e.ID == eUser.ID {
				found = e
				break
			}
		}
		if found == nil || !found.SilentAck {
			t.Fatalf("reloaded entry %s SilentAck = %v, want true", eUser.ID, found != nil && found.SilentAck)
		}

		// Subsequent explicit --re reply clears ephemeral Router.SilentAck and entry SilentAck.
		sp.ReplyWithTopic(mainThread, "补充回复一句", eUser.ID, nil, false, nil, SourceMeta{}, false, "")
		vAfterReply := srv.superStateWithLive(liveIdle)
		if vAfterReply.Router.SilentAck != nil {
			t.Fatalf("Router.SilentAck after explicit reply = %+v, want nil", vAfterReply.Router.SilentAck)
		}
		sp.mu.Lock()
		stillAck := eUser.SilentAck
		sp.mu.Unlock()
		if stillAck {
			t.Fatalf("expected eUser.SilentAck cleared after explicit --re reply")
		}
	})

	t.Run("picked option receipt settled silently marks option card SilentAck and persists", func(t *testing.T) {
		srv, sp, _, _ := newRouterAckTestEnv(t, "claude", "idle", "❯ \n", true)
		base := time.Now().Add(-10 * time.Second)

		sp.mu.Lock()
		eOpt := sp.addEntryReplyLocked("calico", mainThread, "是否归档？", "", "", nil, []string{"归档", "先留着"}, false)
		eOpt.At = base.Add(-5 * time.Second)
		eOpt.Pick = &DecisionPick{State: "picked", Text: "归档", At: base}
		tPick := sp.ingestLocked("chat", mainThread, "you", "[The human picked option \"归档\"]\n归档", "", "", eOpt.ID)
		tPick.At = base
		tPick.Status = "delivered"
		sp.routerAskedAt = base.Add(2 * time.Second)
		sp.routerAskedChat = true
		sp.routerTurnTriggers = []string{tPick.ID}
		sp.routerTurnDeliverAfter = map[string]int64{tPick.ID: idNum(eOpt.ID)}
		sp.routerPendingAck = nil
		sp.mu.Unlock()

		sp.routerSettled(ctx, "r1:p1")

		liveIdle := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "idle"},
		}
		v := srv.superStateWithLive(liveIdle)
		if v.Router.SilentAck == nil || len(v.Router.SilentAck.Entries) != 1 || v.Router.SilentAck.Entries[0] != eOpt.ID {
			t.Fatalf("Router.SilentAck = %+v, want entry %s", v.Router.SilentAck, eOpt.ID)
		}
		sp.mu.Lock()
		if !eOpt.SilentAck {
			sp.mu.Unlock()
			t.Fatalf("expected picked option entry SilentAck = true")
		}
		db, dir := sp.db, sp.dir
		sp.mu.Unlock()
		sp.flush()

		reloaded, err := loadState(db, dir)
		if err != nil {
			t.Fatalf("loadState: %v", err)
		}
		var found *Entry
		for _, e := range reloaded.Entries {
			if e != nil && e.ID == eOpt.ID {
				found = e
				break
			}
		}
		if found == nil || !found.SilentAck {
			t.Fatalf("reloaded picked option entry %s SilentAck = %v, want true", eOpt.ID, found != nil && found.SilentAck)
		}
	})

	t.Run("in-place custom note on option card stamps both user note and card receipt", func(t *testing.T) {
		srv, sp, _, _ := newRouterAckTestEnv(t, "claude", "idle", "❯ \n", true)
		base := time.Now().Add(-10 * time.Second)

		sp.mu.Lock()
		eOpt := sp.addEntryReplyLocked("calico", mainThread, "选哪个分支？", "", "", nil, []string{"main", "dev"}, false)
		eOpt.At = base.Add(-5 * time.Second)
		eOpt.Pick = &DecisionPick{State: "custom", Text: "先放 staging", At: base, InPlace: true}
		eNote := sp.addEntryReLocked("user", mainThread, "先放 staging", "", "", &Quote{Entry: eOpt.ID, Who: "Calico", Text: eOpt.Text})
		eNote.At = base
		eNote.InPlace = true
		tNote := sp.ingestLocked("chat", mainThread, "you", eNote.Text, "", "", eNote.ID)
		tNote.At = base
		tNote.Status = "delivered"
		sp.routerAskedAt = base.Add(2 * time.Second)
		sp.routerAskedChat = true
		sp.routerTurnTriggers = []string{tNote.ID}
		sp.routerTurnDeliverAfter = map[string]int64{tNote.ID: idNum(eNote.ID)}
		sp.routerPendingAck = nil
		sp.mu.Unlock()

		sp.routerSettled(ctx, "r1:p1")

		liveIdle := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "idle"},
		}
		v := srv.superStateWithLive(liveIdle)
		if v.Router.SilentAck == nil || len(v.Router.SilentAck.Entries) != 2 {
			t.Fatalf("Router.SilentAck = %+v, want both note and card entry IDs", v.Router.SilentAck)
		}
		sp.mu.Lock()
		ok := eNote.SilentAck && eOpt.SilentAck
		sp.mu.Unlock()
		if !ok {
			t.Fatalf("expected both eNote.SilentAck (%v) and eOpt.SilentAck (%v) true", eNote.SilentAck, eOpt.SilentAck)
		}
	})

	t.Run("pure background event (worker/timer) emits zero silent_ack and marks zero entries", func(t *testing.T) {
		srv, sp, _, _ := newRouterAckTestEnv(t, "claude", "idle", "❯ \n", true)
		base := time.Now().Add(-10 * time.Second)

		sp.mu.Lock()
		ePrior := sp.addEntryLocked("user", mainThread, "历史消息", "", "")
		ePrior.At = base.Add(-30 * time.Second)
		tWk := sp.ingestLocked("worker", mainThread, "wk-patrol", "report from wk-patrol:\nzero changes", "", routerName, "wk-patrol")
		tWk.At = base
		tWk.Status = "delivered"
		tTimer := sp.ingestLocked("timer", mainThread, "timer:patrol", "scheduled check", "", routerName, "tm1")
		tTimer.At = base
		tTimer.Status = "delivered"
		sp.routerAskedAt = base.Add(2 * time.Second)
		sp.routerAskedChat = false
		sp.routerTurnTriggers = []string{tWk.ID, tTimer.ID}
		sp.routerPendingAck = nil
		sp.mu.Unlock()

		sp.routerSettled(ctx, "r1:p1")

		liveIdle := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "idle"},
		}
		v := srv.superStateWithLive(liveIdle)
		if v.Router.SilentAck != nil {
			t.Fatalf("pure background turn must NOT emit Router.SilentAck, got %+v", v.Router.SilentAck)
		}
		sp.mu.Lock()
		if ePrior.SilentAck {
			sp.mu.Unlock()
			t.Fatalf("pure background turn must NOT mark any entry SilentAck")
		}
		sp.mu.Unlock()
	})

	t.Run("router screen error suppresses silent_ack", func(t *testing.T) {
		srv, sp, _, _ := newRouterAckTestEnv(t, "claude", "idle", "API Error: 500 Internal Server Error\n❯ \n", true)
		base := time.Now().Add(-10 * time.Second)

		sp.mu.Lock()
		sp.routerRetryWaits = []time.Duration{time.Hour}
		eUser := sp.addEntryLocked("user", mainThread, "帮我跑一下", "", "")
		eUser.At = base
		tUser := sp.ingestLocked("chat", mainThread, "you", eUser.Text, "", "", eUser.ID)
		tUser.At = base
		tUser.Status = "delivered"
		sp.routerAskedAt = base.Add(2 * time.Second)
		sp.routerAskedChat = true
		sp.routerTurnTriggers = []string{tUser.ID}
		sp.routerPendingAck = nil
		sp.mu.Unlock()

		sp.routerSettled(ctx, "r1:p1")

		liveIdle := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "idle"},
		}
		v := srv.superStateWithLive(liveIdle)
		if v.Router.SilentAck != nil {
			t.Fatalf("screen error turn must NOT emit Router.SilentAck, got %+v", v.Router.SilentAck)
		}
		sp.mu.Lock()
		sp.cancelRouterRetryLocked()
		acked := eUser.SilentAck
		sp.mu.Unlock()
		if acked {
			t.Fatalf("screen error turn must NOT mark eUser.SilentAck")
		}
	})

	t.Run("normal Calico reply in same turn does not emit silent_ack", func(t *testing.T) {
		srv, sp, _, _ := newRouterAckTestEnv(t, "claude", "idle", "❯ \n", true)
		base := time.Now().Add(-10 * time.Second)

		sp.mu.Lock()
		eUser := sp.addEntryLocked("user", mainThread, "测试一下", "", "")
		eUser.At = base
		tUser := sp.ingestLocked("chat", mainThread, "you", eUser.Text, "", "", eUser.ID)
		tUser.At = base
		tUser.Status = "delivered"
		sp.routerAskedAt = base.Add(1 * time.Second)
		sp.routerAskedChat = true
		sp.routerTurnTriggers = []string{tUser.ID}
		eReply := sp.addEntryLocked("calico", mainThread, "收到，正在处理。", "", "")
		eReply.At = base.Add(3 * time.Second)
		sp.routerPendingAck = nil
		sp.mu.Unlock()

		sp.routerSettled(ctx, "r1:p1")

		liveIdle := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "idle"},
		}
		v := srv.superStateWithLive(liveIdle)
		if v.Router.SilentAck != nil {
			t.Fatalf("replied turn must NOT emit Router.SilentAck, got %+v", v.Router.SilentAck)
		}
		sp.mu.Lock()
		acked := eUser.SilentAck
		sp.mu.Unlock()
		if acked {
			t.Fatalf("replied turn must NOT mark eUser.SilentAck")
		}
	})
}

func TestWebSilentAckVariantCAndMonochromePaw(t *testing.T) {
	t.Parallel()
	requireNode(t)

	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const appSrc = require("./scripts/web-bundle.cjs").readWebAppJS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const cacheSrc = fs.readFileSync("web/cache.js", "utf8");

function createEnv() {
  let fakeNow = 20000;
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const docClickListeners = [];

  function escAttr(s) {
    return String(s || "").replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
  }
  function decodeAttr(s) {
    return String(s || "").replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
  }
  function makeClassList(el) {
    const set = new Set();
    const sync = () => { el._className = [...set].join(" "); };
    return {
      _setFromString(s) { set.clear(); for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c); sync(); },
      add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
      remove: (...cs) => { for (const c of cs) if (c) set.delete(c); sync(); },
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
      contains: (c) => set.has(c),
      [Symbol.iterator]: () => set.values(),
      toString: () => [...set].join(" "),
    };
  }
  function parseHtmlInto(parent, html) {
    parent.children = [];
    parent._textOnly = "";
    const src = String(html || "");
    const tokRe = /(<\/?[a-zA-Z][a-zA-Z0-9-]*(?:[^>"']|"[^"]*"|'[^']*')*\/?>)|([^<]+)/g;
    const stack = [parent];
    let m;
    while ((m = tokRe.exec(src))) {
      if (m[2] !== undefined) {
        const cur = stack[stack.length - 1];
        if (cur && cur.children.length === 0) cur._textOnly = (cur._textOnly || "") + m[2];
        continue;
      }
      const full = m[1];
      const hm = full.match(/^<(\/?)([a-zA-Z][a-zA-Z0-9-]*)([\s\S]*?)(\/?)>$/);
      if (!hm) continue;
      const isClose = hm[1] === "/";
      const tag = hm[2].toUpperCase();
      const attrStr = hm[3] || "";
      const isSelfClose = hm[4] === "/" || tag === "IMG" || tag === "INPUT" || tag === "BR" || tag === "HR" || tag === "PATH" || tag === "ELLIPSE" || tag === "CIRCLE";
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
      stack[stack.length - 1].appendChild(node);
      if (!isSelfClose) stack.push(node);
    }
  }
  function matchesSimple(node, sel) {
    if (!node || !sel) return false;
    for (const rawPart of sel.split(",")) {
      const part = rawPart.trim();
      if (!part) continue;
      if (part.includes(">")) {
        const parts = part.split(">").map((s) => s.trim()).filter(Boolean);
        if (parts.length === 2) {
          if (matchesSimple(node, parts[1]) && node.parentElement && matchesSimple(node.parentElement, parts[0])) return true;
          continue;
        }
      }
      if (part.includes(" ")) {
        const tokens = part.split(/\s+/).filter(Boolean);
        if (!matchesSimple(node, tokens[tokens.length - 1])) continue;
        let cur = node.parentElement, ti = tokens.length - 2;
        while (cur && ti >= 0) { if (matchesSimple(cur, tokens[ti])) ti--; cur = cur.parentElement; }
        if (ti < 0) return true;
        continue;
      }
      let ok = true, rest = part;
      const attrs = [];
      rest = rest.replace(/\[([^\]]+)\]/g, (_, inner) => { attrs.push(inner); return ""; });
      const idM = rest.match(/#([a-zA-Z0-9_-]+)/);
      if (idM) { if (node.id !== idM[1]) ok = false; rest = rest.replace(idM[0], ""); }
      const clss = rest.match(/\.[a-zA-Z0-9_-]+/g) || [];
      for (const cm of clss) { if (!node.classList?.contains(cm.slice(1))) ok = false; rest = rest.replace(cm, ""); }
      if (rest && rest !== "*" && node.tagName !== rest.toUpperCase()) ok = false;
      for (const am of attrs) {
        const eq = am.indexOf("=");
        if (eq >= 0) {
          const k = am.slice(0, eq).trim();
          const v = am.slice(eq + 1).trim().replace(/^["']|["']$/g, "");
          if (node.getAttribute(k) !== v) ok = false;
        } else if (!node.hasAttribute(am.trim())) ok = false;
      }
      if (ok) return true;
    }
    return false;
  }
  function walk(root, pred) {
    for (const ch of root.children || []) {
      if (pred(ch)) return ch;
      const hit = walk(ch, pred);
      if (hit) return hit;
    }
    return null;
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
    const el = {
      id, tagName, nodeType: 1, _className: "", _textOnly: "",
      value: "", hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      title: "", href: "",
      dataset: {}, children: [], parentElement: null, parentNode: null,
      scrollTop: 0, clientHeight: 760, scrollWidth: 600, clientWidth: 600, offsetWidth: 600,
      style: {
        transform: "", opacity: "", transition: "", overflowAnchor: "", willChange: "", width: "", height: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get childNodes() { return el.children; },
      get offsetHeight() { return 40; },
      get scrollHeight() { return Math.max(el.clientHeight, (el.children.length || 1) * 80); },
      get isConnected() { return true; },
      get firstElementChild() { return el.children[0] || null; },
      get firstChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get nextElementSibling() {
        const p = el.parentElement;
        if (!p) return null;
        const idx = p.children.indexOf(el);
        return idx >= 0 ? (p.children[idx + 1] || null) : null;
      },
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get textContent() {
        if (el.children.length) return el.children.map((c) => c.textContent).join("");
        return el._textOnly || "";
      },
      set textContent(v) { el.children = []; el._textOnly = String(v ?? ""); },
      get innerHTML() {
        if (el.children.length) return el.children.map((c) => c.outerHTML).join("");
        return el._textOnly || "";
      },
      set innerHTML(v) { parseHtmlInto(el, v); },
      get outerHTML() {
        const tag = el.tagName.toLowerCase();
        const parts = [];
        if (el.id) parts.push('id="' + escAttr(el.id) + '"');
        if (el._className) parts.push('class="' + escAttr(el._className) + '"');
        for (const [k, v] of attrs.entries()) {
          if (k === "id" || k === "class") continue;
          parts.push(k + '="' + escAttr(v) + '"');
        }
        for (const [dk, dv] of Object.entries(el.dataset)) {
          if (dv === undefined) continue;
          const ak = "data-" + dk.replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
          if (!attrs.has(ak)) parts.push(ak + '="' + escAttr(dv) + '"');
        }
        return (parts.length ? "<" + tag + " " + parts.join(" ") + ">" : "<" + tag + ">") + el.innerHTML + "</" + tag + ">";
      },
      get content() {
        if (el.tagName === "TEMPLATE") return { children: el.children, childNodes: el.children, get firstElementChild() { return el.children[0] || null; } };
        return el._metaContent || "";
      },
      set content(v) { el._metaContent = String(v ?? ""); },
      appendChild(child) {
        if (!child) return child;
        if (child.tagName === "FRAGMENT") {
          for (const sub of [...child.children]) el.appendChild(sub);
          return child;
        }
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el; child.parentNode = el;
        el.children.push(child);
        return child;
      },
      insertBefore(child, ref) {
        if (!child) return child;
        if (child.tagName === "FRAGMENT") {
          for (const sub of [...child.children]) el.insertBefore(sub, ref);
          return child;
        }
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el; child.parentNode = el;
        const idx = ref ? el.children.indexOf(ref) : -1;
        if (idx >= 0) el.children.splice(idx, 0, child);
        else el.children.push(child);
        return child;
      },
      removeChild(child) {
        const idx = el.children.indexOf(child);
        if (idx >= 0) { el.children.splice(idx, 1); child.parentElement = null; child.parentNode = null; }
        return child;
      },
      replaceChild(next, old) {
        const idx = el.children.indexOf(old);
        if (idx < 0) return old;
        if (next.parentElement) next.parentElement.removeChild(next);
        next.parentElement = el; next.parentNode = el;
        el.children[idx] = next;
        old.parentElement = null; old.parentNode = null;
        return old;
      },
      replaceChildren(...ns) {
        for (const c of el.children) { c.parentElement = null; c.parentNode = null; }
        el.children = [];
        for (const n of ns) if (n && typeof n === "object") el.appendChild(n);
      },
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
      after() {},
      contains(target) { let cur = target; while (cur) { if (cur === el) return true; cur = cur.parentElement; } return false; },
      setAttribute(k, v) {
        const sv = String(v);
        if (k === "id") { el.id = sv; return; }
        if (k === "class") { el.className = sv; return; }
        if (k === "title") { el.title = sv; }
        attrs.set(k, sv);
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          el.dataset[dk] = sv;
        }
      },
      getAttribute(k) {
        if (k === "id") return el.id || null;
        if (k === "class") return el._className || null;
        if (k === "title") return el.title || (attrs.has(k) ? attrs.get(k) : null);
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          if (el.dataset[dk] !== undefined) return String(el.dataset[dk]);
        }
        return attrs.has(k) ? attrs.get(k) : null;
      },
      hasAttribute(k) { return el.getAttribute(k) !== null; },
      removeAttribute(k) {
        attrs.delete(k);
        if (k === "title") el.title = "";
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          delete el.dataset[dk];
        }
      },
      matches(sel) { return matchesSimple(el, sel); },
      closest(sel) {
        let cur = el;
        while (cur) { if (matchesSimple(cur, sel)) return cur; cur = cur.parentElement; }
        return null;
      },
      querySelector(sel) {
        if (sel.startsWith(":scope >")) {
          const sub = sel.slice(":scope >".length).trim();
          return el.children.find((c) => matchesSimple(c, sub)) || null;
        }
        return walk(el, (n) => matchesSimple(n, sel));
      },
      querySelectorAll(sel) {
        if (sel.startsWith(":scope >")) {
          const sub = sel.slice(":scope >".length).trim();
          return el.children.filter((c) => matchesSimple(c, sub));
        }
        return collect(el, (n) => matchesSimple(n, sel));
      },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener(type, fn) { const arr = listeners.get(type); if (arr) listeners.set(type, arr.filter((f) => f !== fn)); },
      getBoundingClientRect() { return { top: 0, bottom: 60, left: 0, right: 600, width: 600, height: 60 }; },
      focus() {}, blur() {}, scrollIntoView() {}, showModal() { el.open = true; }, close() { el.open = false; },
    };
    el.classList = makeClassList(el);
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }

  const els = new Map();
  const getEl = (sel) => {
    if (!els.has(sel)) {
      const id = sel.startsWith("#") ? sel.slice(1) : sel;
      const tag = sel.includes("input") ? "TEXTAREA" : "DIV";
      els.set(sel, makeEl(id, tag));
    }
    return els.get(sel);
  };
  const body = makeEl("body", "BODY");
  const htmlEl = makeEl("html", "HTML");
  htmlEl.appendChild(body);
  const vCalico = getEl("#v-calico");
  const scroller = makeEl("super-scroller", "DIV");
  const superThread = getEl("#super-thread");
  const superWorking = getEl("#super-working");
  superWorking.hidden = true;
  scroller.appendChild(superThread);
  scroller.appendChild(superWorking);
  vCalico.appendChild(scroller);
  body.appendChild(vCalico);

  const noop = () => {};
  const ctx = {
    console, Math, Date, JSON, Object, Array, String, Number, Boolean, RegExp, Map, Set, WeakMap, WeakSet, Promise, Error, Symbol,
    parseInt, parseFloat, isNaN, isFinite, encodeURIComponent, decodeURIComponent,
    setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { fn, due: fakeNow + Math.max(0, Number(ms) || 0) }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0, clearInterval: noop,
    requestAnimationFrame: (fn) => { const id = rafSeq++; fn(fakeNow); return id; },
    cancelAnimationFrame: (id) => { rafQueue = rafQueue.filter((r) => r.id !== id); },
    queueMicrotask: (fn) => fn(),
    performance: { now: () => fakeNow },
    innerWidth: 1280, innerHeight: 860, devicePixelRatio: 2,
    visualViewport: { height: 860, width: 1280, offsetTop: 0, scale: 1, addEventListener: noop, removeEventListener: noop },
    navigator: { userAgent: "Mozilla/5.0", platform: "MacIntel", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", protocol: "http:", host: "127.0.0.1:7788" },
    history: { state: {}, replaceState: noop, pushState: noop },
    localStorage: { getItem: () => null, setItem: noop, removeItem: noop },
    sessionStorage: { getItem: () => null, setItem: noop, removeItem: noop },
    matchMedia: () => ({ matches: false, addEventListener: noop }),
    CSS: { escape: (s) => String(s), supports: () => true },
    URL, URLSearchParams,
    Event: class { constructor(t) { this.type = t; } },
    HTMLElement: { prototype: {} }, HTMLDialogElement: { prototype: {} },
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    getComputedStyle: () => ({ opacity: "1", getPropertyValue: () => "" }),
    fetch: async () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => "{}" }),
    addEventListener: noop, removeEventListener: noop, dispatchEvent: noop,
    document: {
      documentElement: htmlEl,
      head: makeEl("head", "HEAD"),
      body,
      activeElement: null, hidden: false, visibilityState: "visible",
      querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
      querySelectorAll: (sel) => collect(body, (n) => matchesSimple(n, sel)),
      getElementById: (id) => getEl("#" + id),
      createElement: (tag) => makeEl("", String(tag || "DIV").toUpperCase()),
      createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
      addEventListener: (type, fn) => { if (type === "click") docClickListeners.push(fn); },
      removeEventListener: noop,
    },
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  vm.runInNewContext(cacheSrc, ctx, { filename: "web/cache.js" });
  const marker = "  boot();\n})();";
  const expose = [
    "  globalThis.__sa = {",
    "    applyLiveSuper, renderSuper,",
    "    setView: (v) => { view = v; },",
    "  };",
    "})();",
  ].join("\n");
  vm.runInNewContext(appSrc.replace(marker, expose), ctx, { filename: "web/app.js" });

  const advance = (ms) => {
    const target = fakeNow + ms;
    while (true) {
      let nextId = null, nextItem = null;
      for (const [id, item] of timers.entries()) {
        if (item.due <= target && (!nextItem || item.due < nextItem.due)) { nextId = id; nextItem = item; }
      }
      if (!nextItem) break;
      fakeNow = nextItem.due;
      timers.delete(nextId);
      nextItem.fn();
    }
    fakeNow = target;
  };
  const clickEl = (target) => {
    const ev = { target, preventDefault() {}, stopPropagation() {} };
    for (const fn of docClickListeners) fn(ev);
  };
  return { T: ctx.__sa, ctx, getEl, advance, clickEl, now: () => fakeNow };
}

// ─── Case 1: Human message silent-ack (1.2s in-place paw + 已记下/Noted -> smooth collapse + in-place .mine paw) ───
{
  const E = createEnv();
  E.T.setView("calico");
  const wk = E.getEl("#super-working");
  const box = E.getEl("#super-thread");

  // Initial idle baseline (seeds superSilentAckSeq = 0)
  const e1 = { id: "e1", role: "user", text: "好的知道了，不用回", at: "2026-12-05T10:00:00Z" };
  E.T.applyLiveSuper({ router: { alive: true, status: "idle" }, entries: [e1], workers: [], pending: [], pinned: [] });
  assert.equal(wk.hidden, true, "starts hidden when idle");
  const mineNode0 = box.querySelector(".mine");
  const bubbleNode0 = mineNode0.querySelector(".msg.user");
  assert.ok(mineNode0 && bubbleNode0, "user message rendered");
  assert.equal(mineNode0.querySelector(".silent-ack"), null, "no paw before silent ack");

  // Router works on chat turn -> shows #super-working
  E.T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "chat" }, entries: [e1], workers: [], pending: [], pinned: [] });
  E.advance(200);
  assert.equal(wk.hidden, false, "#super-working visible during chat thinking");
  const avatarBefore = wk.querySelector(".avatar");

  // Router settles silently -> emits silent_ack seq=1 & e1.silent_ack=true
  const e1Ack = { ...e1, silent_ack: true };
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle", silent_ack: { seq: 1, entries: ["e1"], at: "2026-12-05T10:00:05Z" } },
    entries: [e1Ack],
    workers: [], pending: [], pinned: [],
  });
  assert.equal(wk.hidden, false, "#super-working stays visible for 1.2s silent-ack flash");
  assert.equal(wk.classList.contains("is-ack-flash"), true, "#super-working enters is-ack-flash");
  assert.equal(wk.querySelector(".avatar"), avatarBefore, "#super-working transitions IN-PLACE keeping same avatar");
  assert.ok(wk.querySelector(".wk-wrap .ack-paw"), "#super-working renders monochrome SVG paw");
  assert.equal(wk.querySelector(".wk-t").textContent, "已记下", "ZH silent-ack label is 已记下");

  // Check in-place user message paw (exact same DOM node promoted!)
  assert.equal(box.querySelector(".mine"), mineNode0, ".mine promoted in-place without teardown");
  assert.equal(mineNode0.querySelector(".msg.user"), bubbleNode0, ".msg.user bubble preserved in-place");
  assert.equal(mineNode0.classList.contains("has-silent-ack"), true, ".mine gains has-silent-ack");
  const ackBtn = mineNode0.querySelector(".silent-ack-slot button.silent-ack");
  assert.ok(ackBtn && ackBtn.querySelector(".ack-paw"), "in-place monochrome SVG paw rendered beside user bubble");
  assert.equal(ackBtn.getAttribute("title"), "已记下", "paw tooltip shows 已记下");
  assert.equal(mineNode0.querySelector(".silent-ack-slot .ack-reveal-txt").textContent, "已记下", "hover/tap reveal text is 已记下");

  // Tap toggles reveal; outside click collapses it
  E.clickEl(ackBtn);
  assert.equal(ackBtn.classList.contains("is-revealed"), true, "tap reveals label");
  assert.equal(ackBtn.getAttribute("aria-expanded"), "true", "aria-expanded becomes true");
  E.clickEl(E.getEl("#v-calico"));
  assert.equal(ackBtn.classList.contains("is-revealed"), false, "outside click collapses reveal");

  // Switch to EN during flash -> updates to "Noted"
  E.ctx.CalicoI18n.setLang("en");
  E.T.renderSuper({ force: true });
  assert.equal(wk.querySelector(".wk-t").textContent, "Noted", "EN silent-ack label is Noted");
  assert.equal(box.querySelector(".mine .silent-ack").getAttribute("title"), "Noted", "EN paw tooltip is Noted");
  assert.equal(box.querySelector(".mine .silent-ack-slot .ack-reveal-txt").textContent, "Noted", "EN paw reveal text is Noted");
  E.ctx.CalicoI18n.setLang("zh");
  E.T.renderSuper({ force: true });

  // Timing: still visible at 1100ms -> leaving at 1200ms -> smooth collapse at 1440ms -> hidden at 1660ms
  E.advance(1100);
  assert.equal(wk.hidden, false, "still visible at 1100ms");
  assert.equal(wk.classList.contains("is-ack-leaving"), false, "not leaving yet at 1100ms");
  E.advance(100);
  assert.equal(wk.classList.contains("is-ack-leaving"), true, "starts smooth fade-out at 1200ms");
  assert.equal(wk.hidden, false, "stays mounted during 240ms smooth exit");
  E.advance(260);
  assert.equal(wk.hidden, false, "stays mounted during the 200ms smooth collapse (no single-frame drop)");
  assert.equal(wk.classList.contains("is-ack-collapsing"), true, "enters smooth collapse right after the fade");
  assert.equal(wk.classList.contains("is-ack-collapsed"), true, "collapse target class armed");
  assert.equal(wk.style.getPropertyValue("--ack-collapse-h"), "40px", "collapse seeds the measured row height");
  assert.equal(wk.classList.contains("is-ack-leaving"), true, "keeps the faded state while collapsing");
  E.advance(210);
  assert.equal(wk.hidden, true, "collapses cleanly after the smooth collapse lands");
  assert.equal(wk.classList.contains("is-ack-leaving"), false, "leaving class cleaned up");
  assert.equal(wk.classList.contains("is-ack-collapsing"), false, "collapse class cleaned up");
  assert.equal(wk.classList.contains("is-ack-collapsed"), false, "collapse target class cleaned up");
  assert.equal(wk.style.getPropertyValue("--ack-collapse-h"), "", "inline collapse height cleaned up");
  assert.ok(box.querySelector(".mine .silent-ack .ack-paw"), "in-place paw remains permanently on user bubble");
}

// ─── Case 2: Picked option receipt silent-ack flashes #super-working without stacking a paw on .reply-receipt ───
{
  const E = createEnv();
  E.T.setView("calico");
  const wk = E.getEl("#super-working");
  const box = E.getEl("#super-thread");

  const eOpt = {
    id: "e10",
    role: "calico",
    text: "是否归档这次巡检？",
    options: ["归档", "先留着"],
    pick: { state: "picked", text: "归档", at: "2026-12-05T10:01:00Z" },
    at: "2026-12-05T10:00:30Z",
  };
  E.T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "chat" }, entries: [eOpt], workers: [], pending: [], pinned: [] });
  E.advance(200);
  assert.equal(box.querySelector(".reply-receipt-wrap"), null, "unwrapped bare .reply-receipt before silent_ack");
  assert.ok(box.querySelector("details.reply-receipt"), "bare .reply-receipt rendered");

  const eOptAck = { ...eOpt, silent_ack: true };
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle", silent_ack: { seq: 2, entries: ["e10"], at: "2026-12-05T10:01:05Z" } },
    entries: [eOptAck],
    workers: [], pending: [], pinned: [],
  });
  assert.equal(wk.hidden, false, "#super-working shows silent-ack flash for picked option");
  assert.equal(wk.querySelector(".wk-t").textContent, "已记下", "option silent-ack shows 已记下");
  assert.equal(box.querySelector(".reply-receipt-wrap"), null, "picked option receipt does not wrap or stack a paw");
  assert.equal(box.querySelector("details.reply-receipt ~ .silent-ack-slot"), null, "zero silent-ack paw stacked beside picked receipt");
  assert.equal(box.querySelector(".msg.assistant svg.ack-paw"), null, "zero ack-paw SVG inside decision message");
  const settledRec = box.querySelector("details.reply-receipt");
  assert.ok(settledRec && settledRec.querySelector(".rr-ico") && settledRec.querySelectorAll(".rr-ico ellipse").length === 4 && settledRec.querySelector(".rr-ico path"), "picked option receipt uses its own static bare left green paw");
}

// ─── Case 3: Pure background event emits zero paw & keeps #super-working silent ───
{
  const E = createEnv();
  E.T.setView("calico");
  const wk = E.getEl("#super-working");
  const box = E.getEl("#super-thread");

  const e1 = { id: "e1", role: "user", text: "之前的话", at: "2026-12-05T09:00:00Z" };
  E.T.applyLiveSuper({ router: { alive: true, status: "idle" }, entries: [e1], workers: [], pending: [], pinned: [] });
  E.T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "background" }, entries: [e1], workers: [], pending: [], pinned: [] });
  E.advance(250);
  assert.equal(wk.hidden, true, "pure background turn stays silent in main chat");
  E.T.applyLiveSuper({ router: { alive: true, status: "idle" }, entries: [e1], workers: [], pending: [], pinned: [] });
  assert.equal(wk.hidden, true, "pure background finish stays hidden with zero flash");
  assert.equal(box.querySelector(".silent-ack"), null, "pure background finish drops zero paws");
}

// ─── Case 4: Reload preserves persisted paw without replaying 1.2s flash + CalicoCache keeps silent_ack ───
{
  const E = createEnv();
  E.T.setView("calico");
  const wk = E.getEl("#super-working");
  const box = E.getEl("#super-thread");

  // First snapshot after reload already carries silent_ack seq=7 and e1.silent_ack=true
  const e1 = { id: "e1", role: "user", text: "刷新前已记下的消息", silent_ack: true, at: "2026-12-05T10:00:00Z" };
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle", silent_ack: { seq: 7, entries: ["e1"], at: "2026-12-05T10:00:05Z" } },
    entries: [e1],
    workers: [], pending: [], pinned: [],
  });
  assert.equal(wk.hidden, true, "reload MUST NOT replay 1.2s bottom-left flash");
  assert.ok(box.querySelector(".mine.has-silent-ack .silent-ack .ack-paw"), "reload preserves subtle monochrome paw on user bubble");

  // Verify web/cache.js compactEntry preserves silent_ack
  const compact = E.ctx.__calicoCache.compactPayload({
    router: { alive: true, status: "idle", silent_ack: { seq: 7, entries: ["e1"] } },
    entries: [e1],
    workers: [], pending: [], pinned: [],
  }, { ok: true, machines: [], agents: [], shells: [] });
  assert.equal(compact.sup.entries[0].silent_ack, true, "cache compactEntry preserves silent_ack=true");
  assert.equal(compact.sup.router.silent_ack, undefined, "cache does NOT persist ephemeral router.silent_ack");
}

// ─── Case 5: A new turn arriving mid-collapse cancels the collapse and keeps the row ───
{
  const E = createEnv();
  E.T.setView("calico");
  const wk = E.getEl("#super-working");

  const e1 = { id: "e1", role: "user", text: "先别急，我再说一句", at: "2026-12-05T10:00:00Z" };
  E.T.applyLiveSuper({ router: { alive: true, status: "idle" }, entries: [e1], workers: [], pending: [], pinned: [] });
  E.T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "chat" }, entries: [e1], workers: [], pending: [], pinned: [] });
  E.advance(200);
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle", silent_ack: { seq: 1, entries: ["e1"], at: "2026-12-05T10:00:05Z" } },
    entries: [{ ...e1, silent_ack: true }],
    workers: [], pending: [], pinned: [],
  });
  E.advance(1200 + 240 + 40);
  assert.equal(wk.classList.contains("is-ack-collapsing"), true, "collapse in flight before the new turn");
  assert.equal(wk.hidden, false, "row still mounted mid-collapse");

  E.T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "chat" }, entries: [e1], workers: [], pending: [], pinned: [] });
  assert.equal(wk.hidden, false, "row stays mounted while the new turn's thinking row is pending");
  E.advance(200); // SUPER_BUSY_SHOW_MS: the thinking row takes over the slot
  assert.equal(wk.hidden, false, "new turn keeps #super-working visible");
  assert.equal(wk.classList.contains("is-ack-collapsing"), false, "collapse class cancelled by the new turn");
  assert.equal(wk.classList.contains("is-ack-collapsed"), false, "collapse target class cancelled by the new turn");
  assert.equal(wk.style.getPropertyValue("--ack-collapse-h"), "", "inline collapse height cleared by the new turn");
  E.advance(500);
  assert.equal(wk.hidden, false, "cancelled collapse timer must not hide the row later");
}

// ─── Case 6: Harmless SSE heartbeat during 240ms is-ack-leaving fade-out must NOT hard-hide #super-working ───
{
  const E = createEnv();
  E.T.setView("calico");
  const wk = E.getEl("#super-working");

  const e1 = { id: "e1", role: "user", text: "记下来就好，不需要回复", at: "2026-12-05T10:00:00Z" };
  E.T.applyLiveSuper({ router: { alive: true, status: "idle" }, entries: [e1], workers: [], pending: [], pinned: [] });
  E.T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "chat" }, entries: [e1], workers: [], pending: [], pinned: [] });
  E.advance(200);
  const e1Ack = { ...e1, silent_ack: true };
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle", silent_ack: { seq: 1, entries: ["e1"], at: "2026-12-05T10:00:05Z" } },
    entries: [e1Ack],
    workers: [], pending: [], pinned: [],
  });
  E.advance(1200);
  assert.equal(wk.classList.contains("is-ack-leaving"), true, "enters 240ms fade-out at 1200ms");
  assert.equal(wk.hidden, false, "still mounted during fade-out");

  // Unrelated SSE metadata push 80ms into fade-out must NOT cut off fade-out or hard-hide #super-working!
  E.advance(80);
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle", context: 36, silent_ack: { seq: 1, entries: ["e1"], at: "2026-12-05T10:00:05Z" } },
    entries: [e1Ack],
    workers: [], pending: [], pinned: [],
  });
  assert.equal(wk.hidden, false, "SSE heartbeat mid-fade must NOT hard-hide #super-working");
  assert.equal(wk.classList.contains("is-ack-leaving"), true, "SSE heartbeat mid-fade preserves is-ack-leaving");

  // Fade finishes -> enters smooth collapse -> hides cleanly
  E.advance(180);
  assert.equal(wk.hidden, false, "enters smooth collapse after fade");
  assert.equal(wk.classList.contains("is-ack-collapsing"), true, "smooth collapse arms cleanly after SSE heartbeat");
  E.advance(220);
  assert.equal(wk.hidden, true, "hides cleanly after smooth collapse finishes");
}

console.log("ALL_SILENT_ACK_VM_TESTS_OK");
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("silent ack VM test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
