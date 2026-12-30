package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

func TestMsgSyncIncrementalAppendDelta(t *testing.T) {
	t.Parallel()
	tr := &transcript{format: "acp", tools: map[string]*Message{}}
	for i := 0; i < 29; i++ {
		tr.add(&Message{Kind: "user", Text: fmt.Sprintf("q-%d", i)})
		tr.add(&Message{Kind: "assistant", Text: fmt.Sprintf("a-%d", i)})
	}
	tr.add(&Message{Kind: "user", Text: "final question"})
	tr.add(&Message{Kind: "assistant", Text: "Hello"})

	var ms msgSync
	p0 := ms.patch(tr)
	if p0 == nil || p0.Base != 0 || p0.From != 0 || len(p0.Msgs) != 60 || p0.Pos != nil || p0.AppendText != "" {
		t.Fatalf("initial patch unexpected: %+v", p0)
	}
	if pNil := ms.patch(tr); pNil != nil {
		t.Fatalf("unchanged transcript must emit nil patch, got %+v", pNil)
	}

	// Append text suffix to trailing assistant message -> compact {pos, append_text} delta.
	tail := tr.msgs[len(tr.msgs)-1]
	tail.Text += " world"
	p1 := ms.patch(tr)
	if p1 == nil || p1.Pos == nil || *p1.Pos != 59 || p1.AppendText != " world" || p1.Msgs != nil {
		t.Fatalf("expected append delta at pos 59, got %+v", p1)
	}
	wire, err := json.Marshal(p1)
	if err != nil {
		t.Fatalf("marshal delta patch: %v", err)
	}
	if strings.Contains(string(wire), `"msgs"`) {
		t.Fatalf("delta patch JSON must omit msgs field, got %s", string(wire))
	}
	if !strings.Contains(string(wire), `"pos":59`) || !strings.Contains(string(wire), `"append_text":" world"`) {
		t.Fatalf("delta patch JSON missing pos/append_text: %s", string(wire))
	}
	var decoded msgPatch
	if err := json.Unmarshal(wire, &decoded); err != nil {
		t.Fatalf("unmarshal delta patch: %v", err)
	}
	if decoded.Pos == nil || *decoded.Pos != 59 || decoded.AppendText != " world" {
		t.Fatalf("round-trip decoded delta mismatch: %+v", decoded)
	}

	// Second consecutive append chains cleanly.
	tail.Text += " 🚀!"
	p2 := ms.patch(tr)
	if p2 == nil || p2.Pos == nil || *p2.Pos != 59 || p2.AppendText != " 🚀!" {
		t.Fatalf("second append delta unexpected: %+v", p2)
	}

	// Non-prefix rewrite on trailing assistant message falls back to full message patch.
	tail.Text = "Rewritten report"
	p3 := ms.patch(tr)
	if p3 == nil || p3.Pos != nil || p3.AppendText != "" || p3.From != 59 || len(p3.Msgs) != 1 || p3.Msgs[0].Text != "Rewritten report" {
		t.Fatalf("rewrite must fall back to full patch, got %+v", p3)
	}

	// Metadata change (Phase) alongside text append falls back to full message patch.
	tail.Phase = "interim"
	tail.Text += " more"
	p4 := ms.patch(tr)
	if p4 == nil || p4.Pos != nil || p4.AppendText != "" || len(p4.Msgs) != 1 || p4.Msgs[0].Phase != "interim" {
		t.Fatalf("metadata change must fall back to full patch, got %+v", p4)
	}

	// Non-assistant trailing message append does not emit assistant append delta. The view shows whole
	// turns, so it stays put.
	tr.add(&Message{Kind: "tool", Name: "run_command", Input: "go test"})
	p5 := ms.patch(tr)
	if p5 == nil || p5.Pos != nil || p5.Base != 0 || p5.From != 60 || len(p5.Msgs) != 1 || p5.Msgs[0].Kind != "tool" {
		t.Fatalf("new trailing tool msg patch unexpected: %+v", p5)
	}
	tr.msgs[len(tr.msgs)-1].Output = "PASS"
	p6 := ms.patch(tr)
	if p6 == nil || p6.Pos != nil || len(p6.Msgs) != 1 || p6.Msgs[0].Output != "PASS" {
		t.Fatalf("tool output update must send full tool msg, got %+v", p6)
	}

	// Plan update forces full patch carrying Plan.
	tr.add(&Message{Kind: "assistant", Text: "Plan done"})
	_ = ms.patch(tr)
	tr.lastPlan = &Message{Kind: "tool", Name: "update_steps", Detail: `[{"title":"x","status":"done"}]`}
	tr.msgs[len(tr.msgs)-1].Text += "!"
	p7 := ms.patch(tr)
	if p7 == nil || p7.Pos != nil || p7.Plan == nil || len(p7.Msgs) != 1 {
		t.Fatalf("plan change alongside text append must send full patch with Plan, got %+v", p7)
	}
}

func TestStreamChatKeepaliveWindowAndFlushBeforeSlowRPC(t *testing.T) {
	t.Parallel()
	now := time.Now()
	dummyTr := &transcript{}

	// Unit checks for isStreamChatFast keepalive window.
	if !isStreamChatFast("working", dummyTr, time.Time{}, now) {
		t.Fatal("working status must use fast cadence")
	}
	if !isStreamChatFast("starting", dummyTr, time.Time{}, now) {
		t.Fatal("starting status must use fast cadence")
	}
	if isStreamChatFast("idle", dummyTr, time.Time{}, now) {
		t.Fatal("idle without recent write must use slow cadence")
	}
	if !isStreamChatFast("idle", dummyTr, now.Add(-1400*time.Millisecond), now) {
		t.Fatal("idle within 1.5s write keepalive window must stay on fast cadence")
	}
	if !isStreamChatFast("done", dummyTr, now.Add(-500*time.Millisecond), now) {
		t.Fatal("done within 1.5s write keepalive window must stay on fast cadence")
	}
	if isStreamChatFast("idle", dummyTr, now.Add(-1500*time.Millisecond), now) {
		t.Fatal("idle at/after 1.5s write keepalive window must return to slow cadence")
	}
	if isStreamChatFast("working", nil, now, now) {
		t.Fatal("nil transcript must never use fast cadence")
	}

	// Integration check: fullPoll flushes transcript BEFORE a slow agent.get RPC.
	dir := t.TempDir()
	paneID := "w9:p1"
	logPath := filepath.Join(dir, "slow-rpc.jsonl")
	appendLine := func(entry acpLogEntry) {
		t.Helper()
		b, _ := json.Marshal(entry)
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write(append(b, '\n'))
		_ = f.Close()
	}
	appendLine(acpLogEntry{Type: "user", Text: "go"})
	appendLine(acpLogEntry{Type: "assistant_chunk", ID: "m1", Text: "Init"})

	var mu sync.Mutex
	var agentGetSeq int
	var secondAgentGetDoneAt time.Time
	slowConn := &herdrConn{
		dial: func(ctx context.Context) (net.Conn, error) {
			c1, c2 := net.Pipe()
			go func() {
				defer c2.Close()
				line, err := bufio.NewReader(c2).ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct {
					ID     string         `json:"id"`
					Method string         `json:"method"`
					Params map[string]any `json:"params"`
				}
				_ = json.Unmarshal(line, &req)
				var res any
				switch req.Method {
				case "agent.get":
					mu.Lock()
					agentGetSeq++
					seq := agentGetSeq
					mu.Unlock()
					if seq == 2 {
						// Delay 2nd fullPoll agent.get by 260ms; pre-RPC flush must deliver
						// our pending chunk BEFORE this RPC finishes.
						time.Sleep(260 * time.Millisecond)
						mu.Lock()
						secondAgentGetDoneAt = time.Now()
						mu.Unlock()
					}
					res = map[string]any{
						"agent": map[string]any{
							"name":         "wk-slow",
							"agent":        "cursor",
							"agent_status": "idle",
							"cwd":          dir,
						},
					}
				case "pane.read":
					res = map[string]any{"read": map[string]any{"text": "", "revision": 1}}
				default:
					res = map[string]any{"ok": true}
				}
				b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
				_, _ = c2.Write(append(b, '\n'))
			}()
			return c1, nil
		},
	}

	h := &Herdr{
		local:      &Machine{ID: "", Name: "hub", Home: dir, Local: true, Online: true, Agents: []string{"cursor"}, conn: slowConn},
		remote:     map[string]*Machine{},
		names:      map[string]string{},
		named:      map[string]string{},
		runs:       map[string][2]string{},
		asks:       map[string]askCheck{},
		lastListOK: map[string]bool{"": true},
	}
	srv := &Server{herdr: h, token: "tok", home: dir, web: fstest.MapFS{}}
	td := srv.bridgeTranscriptDir("cursor")
	_ = os.MkdirAll(td, 0o700)
	_ = writeACPPaneMeta(td, acpPaneMeta{PaneID: paneID, SessionID: "s-slow", Path: logPath})

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/panes/{id}/chat", srv.streamChat)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/panes/"+paneID+"/chat", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	type sseEv struct {
		name string
		data string
		at   time.Time
	}
	evCh := make(chan sseEv, 32)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		var name string
		for sc.Scan() {
			ln := sc.Text()
			if strings.HasPrefix(ln, "event: ") {
				name = strings.TrimPrefix(ln, "event: ")
			} else if strings.HasPrefix(ln, "data: ") {
				evCh <- sseEv{name: name, data: strings.TrimPrefix(ln, "data: "), at: time.Now()}
				name = ""
			}
		}
	}()

	waitEv := func(want string, pred func(string) bool, timeout time.Duration) sseEv {
		t.Helper()
		tm := time.NewTimer(timeout)
		defer tm.Stop()
		for {
			select {
			case ev := <-evCh:
				if ev.name == want && (pred == nil || pred(ev.data)) {
					return ev
				}
			case <-tm.C:
				t.Fatalf("timed out waiting for %q", want)
			}
		}
	}

	// Wait for initial patch & live (status=idle, so next wake is the 700ms fullPoll!).
	waitEv("patch", func(d string) bool { return strings.Contains(d, `"text":"Init"`) }, 2*time.Second)
	waitEv("live", func(d string) bool { return strings.Contains(d, `"status":"idle"`) }, 2*time.Second)

	// Append right before the 700ms fullPoll triggers (idle -> no fast tick between polls).
	time.Sleep(400 * time.Millisecond)
	appendLine(acpLogEntry{Type: "assistant_chunk", ID: "m1", Text: "-pre-rpc"})
	evPatch := waitEv("patch", func(d string) bool { return strings.Contains(d, `"append_text":"-pre-rpc"`) }, 1500*time.Millisecond)

	// Wait briefly for the 260ms delayed 2nd agent.get RPC to finish and verify flush happened BEFORE it.
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		doneAt := secondAgentGetDoneAt
		mu.Unlock()
		if !doneAt.IsZero() {
			if !evPatch.at.Before(doneAt.Add(-100 * time.Millisecond)) {
				t.Fatalf("expected fullPoll to flush transcript BEFORE slow 260ms agent.get finished: patchAt=%v agentGetDoneAt=%v", evPatch.at, doneAt)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timed out waiting for second agent.get RPC completion")
}

func TestWebStream60fpsPacerScrollAndFreezeContracts(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const root = process.argv[1];
const bundle = require(path.resolve(root, "scripts/web-bundle.cjs"));
const appSrc = bundle.readWebInlinedAppJS(root);
const cssSrc = bundle.readWebAppCSS(root);
const i18nSrc = fs.readFileSync(path.join(root, "web/i18n.js"), "utf8");

// Static checks: jerky smooth scroll restart & THREAD_PIN_SMOOTH_DELAYS removed; CSS suppresses bounce under .is-stream-pacing.
assert.ok(!appSrc.includes("THREAD_PIN_SMOOTH_DELAYS"), "THREAD_PIN_SMOOTH_DELAYS must be removed");
assert.ok(cssSrc.includes(".msg.assistant.is-stream-pacing [data-wd-stream-in]"), "CSS must suppress data-wd-stream-in bounce while pacer is active");

function createDomEnv(opts = {}) {
  let nowMs = 1000;
  let rafSeq = 1;
  let rafQueue = [];
  let timerSeq = 1;
  const timers = new Map();
  let reducedMotion = !!opts.reducedMotion;
  let docHidden = false;
  const docListeners = new Map();
  let scrollToCalls = [];
  let selectionObj = { isCollapsed: true, rangeCount: 0, containsNode: () => false };

  function makeClassList(el) {
    const set = new Set();
    const sync = () => { el._className = [...set].join(" "); };
    return {
      add(...cs) { for (const c of cs) if (c) set.add(c); sync(); },
      remove(...cs) { for (const c of cs) set.delete(c); sync(); },
      toggle(c, force) { const on = force === undefined ? !set.has(c) : !!force; if (on) set.add(c); else set.delete(c); sync(); return on; },
      contains(c) { return set.has(c); },
      [Symbol.iterator]() { return set.values(); },
      setFromString(s) { set.clear(); for (const c of String(s || "").split(/\s+/).filter(Boolean)) set.add(c); sync(); },
    };
  }

  function makeTextNode(val) {
    return {
      nodeType: 3,
      _nodeValue: String(val || ""),
      parentNode: null,
      parentElement: null,
      get nodeValue() { return this._nodeValue; },
      set nodeValue(v) { this._nodeValue = String(v || ""); },
      appendData(d) { this._nodeValue += String(d || ""); },
      get textContent() { return this._nodeValue; },
      set textContent(v) { this._nodeValue = String(v || ""); },
    };
  }

  function escHtml(s) {
    return String(s || "").replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
  }

  function serializeNode(n) {
    if (!n) return "";
    if (n.nodeType === 3) return escHtml(n.nodeValue);
    const tag = n.tagName.toLowerCase();
    const attrs = [];
    if (n.id) attrs.push('id="' + n.id + '"');
    if (n.className) attrs.push('class="' + n.className + '"');
    for (const [k, v] of n._attrs.entries()) attrs.push(k + '="' + String(v).replace(/"/g, "&quot;") + '"');
    for (const [k, v] of Object.entries(n.dataset)) {
      if (v === undefined) continue;
      const ak = "data-" + k.replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
      if (!n._attrs.has(ak)) attrs.push(ak + '="' + String(v).replace(/"/g, "&quot;") + '"');
    }
    const open = "<" + tag + (attrs.length ? " " + attrs.join(" ") : "") + ">";
    if (tag === "br" || tag === "hr" || tag === "img") return open;
    return open + n.childNodes.map(serializeNode).join("") + "</" + tag + ">";
  }

  function parseHtmlInto(parent, html) {
    parent.childNodes.length = 0;
    parent.children.length = 0;
    const stack = [parent];
    const re = /<(\/)?([a-zA-Z0-9-]+)([^>]*)>|([^<]+)/g;
    let m;
    while ((m = re.exec(String(html || ""))) !== null) {
      const cur = stack[stack.length - 1];
      if (m[4] !== undefined) {
        const txt = m[4].replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&amp;/g, "&");
        const tn = makeTextNode(txt);
        tn.parentNode = cur;
        tn.parentElement = cur;
        cur.childNodes.push(tn);
        continue;
      }
      const isClose = !!m[1];
      const tag = m[2].toUpperCase();
      const rawAttrs = m[3] || "";
      if (isClose) {
        if (stack.length > 1) stack.pop();
        continue;
      }
      const node = makeEl("", tag);
      const attrRe = /([a-zA-Z0-9:-]+)(?:=(?:"([^"]*)"|'([^']*)'))?/g;
      let am;
      while ((am = attrRe.exec(rawAttrs)) !== null) {
        const k = am[1], v = am[2] ?? am[3] ?? "";
        if (k === "class") node.className = v;
        else if (k === "id") node.id = v;
        else if (k.startsWith("data-")) {
          const camel = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          node.dataset[camel] = v;
          node._attrs.set(k, v);
        } else {
          node._attrs.set(k, v);
        }
      }
      cur.appendChild(node);
      const selfClose = rawAttrs.trim().endsWith("/") || tag === "BR" || tag === "HR" || tag === "IMG" || tag === "INPUT";
      if (!selfClose) stack.push(node);
    }
  }

  function matchesSimple(el, sel) {
    if (!el || el.nodeType !== 1) return false;
    return sel.split(",").some((part) => {
      const s = part.trim();
      if (!s) return false;
      if (s.includes(" > ")) {
        const segs = s.split(" > ").map((x) => x.trim());
        if (!matchesSimple(el, segs[segs.length - 1])) return false;
        let p = el.parentElement;
        for (let i = segs.length - 2; i >= 0; i--) {
          if (!p || !matchesSimple(p, segs[i])) return false;
          p = p.parentElement;
        }
        return true;
      }
      if (s.includes(" ")) {
        const segs = s.split(/\s+/).filter(Boolean);
        if (!matchesSimple(el, segs[segs.length - 1])) return false;
        let p = el.parentElement;
        for (let i = segs.length - 2; i >= 0; i--) {
          while (p && !matchesSimple(p, segs[i])) p = p.parentElement;
          if (!p) return false;
          p = p.parentElement;
        }
        return true;
      }
      let rest = s;
      const attrMatches = [];
      rest = rest.replace(/\[([^\]]+)\]/g, (_, expr) => {
        const eq = expr.indexOf("=");
        if (eq < 0) attrMatches.push([expr.trim(), null]);
        else attrMatches.push([expr.slice(0, eq).trim(), expr.slice(eq + 1).trim().replace(/^["']|["']$/g, "")]);
        return "";
      });
      const cls = [];
      rest = rest.replace(/\.([a-zA-Z0-9_-]+)/g, (_, c) => { cls.push(c); return ""; });
      let idWant = "";
      rest = rest.replace(/#([a-zA-Z0-9_-]+)/g, (_, id) => { idWant = id; return ""; });
      const tagWant = rest.trim().toUpperCase();
      if (tagWant && el.tagName !== tagWant) return false;
      if (idWant && el.id !== idWant) return false;
      for (const c of cls) if (!el.classList.contains(c)) return false;
      for (const [k, v] of attrMatches) {
        const got = el.getAttribute(k);
        if (got === null) return false;
        if (v !== null && got !== v) return false;
      }
      return true;
    });
  }

  function walkFind(root, pred) {
    for (const c of root.children) {
      if (pred(c)) return c;
      const hit = walkFind(c, pred);
      if (hit) return hit;
    }
    return null;
  }
  function walkAll(root, pred, out = []) {
    for (const c of root.children) {
      if (pred(c)) out.push(c);
      walkAll(c, pred, out);
    }
    return out;
  }

  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map();
    const styles = new Map();
    const el = {
      id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
      hidden: false, inert: false, disabled: false, open: false,
      _className: "", _attrs: new Map(), dataset: {},
      childNodes: [], children: [],
      parentElement: null, parentNode: null,
      _scrollTop: 0, _scrollHeight: 800, clientHeight: 400, clientWidth: 680, scrollWidth: 680,
      style: {
        overflowAnchor: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get scrollTop() { return el._scrollTop; },
      set scrollTop(v) { el._scrollTop = Math.max(0, Math.min(Math.max(0, el._scrollHeight - el.clientHeight), Number(v) || 0)); },
      get scrollHeight() { return el._scrollHeight; },
      set scrollHeight(v) { el._scrollHeight = Number(v) || 0; },
      get isConnected() { return el._connected !== false; },
      get className() { return el._className; },
      set className(v) { el.classList.setFromString(v); },
      get firstChild() { return el.childNodes[0] || null; },
      get lastChild() { return el.childNodes[el.childNodes.length - 1] || null; },
      get firstElementChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get childElementCount() { return el.children.length; },
      get nextElementSibling() {
        const p = el.parentElement;
        if (!p) return null;
        const i = p.children.indexOf(el);
        return i >= 0 ? (p.children[i + 1] || null) : null;
      },
      get textContent() { return el.childNodes.map((n) => n.textContent).join(""); },
      set textContent(v) {
        el.childNodes.length = 0; el.children.length = 0;
        const tn = makeTextNode(v); tn.parentNode = el; tn.parentElement = el;
        el.childNodes.push(tn);
      },
      get innerHTML() { return el.childNodes.map(serializeNode).join(""); },
      set innerHTML(v) { parseHtmlInto(el, v); },
      get outerHTML() { return serializeNode(el); },
      setAttribute(k, v) {
        const s = String(v);
        if (k === "class") { el.className = s; return; }
        if (k === "id") { el.id = s; return; }
        el._attrs.set(k, s);
        if (k.startsWith("data-")) {
          const camel = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          el.dataset[camel] = s;
        }
      },
      getAttribute(k) {
        if (k === "class") return el.className || null;
        if (k === "id") return el.id || null;
        if (el._attrs.has(k)) return el._attrs.get(k);
        if (k.startsWith("data-")) {
          const camel = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          if (el.dataset[camel] !== undefined) return String(el.dataset[camel]);
        }
        return null;
      },
      hasAttribute(k) { return el.getAttribute(k) !== null; },
      removeAttribute(k) {
        el._attrs.delete(k);
        if (k.startsWith("data-")) {
          const camel = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          delete el.dataset[camel];
        }
      },
      appendChild(child) {
        if (child.parentNode) child.parentNode.removeChild?.(child);
        child.parentNode = el;
        child.parentElement = el;
        el.childNodes.push(child);
        if (child.nodeType === 1) el.children.push(child);
        return child;
      },
      insertBefore(child, ref) {
        if (child.parentNode) child.parentNode.removeChild?.(child);
        child.parentNode = el;
        child.parentElement = el;
        const nIdx = ref ? el.childNodes.indexOf(ref) : -1;
        if (nIdx >= 0) el.childNodes.splice(nIdx, 0, child);
        else el.childNodes.push(child);
        if (child.nodeType === 1) {
          const eIdx = ref ? el.children.indexOf(ref) : -1;
          if (eIdx >= 0) el.children.splice(eIdx, 0, child);
          else el.children.push(child);
        }
        return child;
      },
      removeChild(child) {
        const ni = el.childNodes.indexOf(child);
        if (ni >= 0) el.childNodes.splice(ni, 1);
        const ei = el.children.indexOf(child);
        if (ei >= 0) el.children.splice(ei, 1);
        child.parentNode = null;
        child.parentElement = null;
        return child;
      },
      remove() { el.parentElement?.removeChild(el); },
      replaceWith(next) {
        const p = el.parentElement;
        if (!p) return;
        p.insertBefore(next, el);
        p.removeChild(el);
      },
      insertAdjacentHTML(pos, html) {
        const tmp = makeEl("", "TEMPLATE");
        parseHtmlInto(tmp, html);
        const kids = [...tmp.childNodes];
        if (pos === "afterbegin") {
          const first = el.childNodes[0] || null;
          for (const k of kids) el.insertBefore(k, first);
        } else {
          for (const k of kids) el.appendChild(k);
        }
      },
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, new Set()); listeners.get(t).add(fn); },
      removeEventListener(t, fn) { listeners.get(t)?.delete(fn); },
      dispatch(t, extra = {}) {
        const ev = { type: t, target: el, currentTarget: el, preventDefault() {}, stopPropagation() {}, ...extra };
        for (const fn of [...(listeners.get(t) || [])]) fn(ev);
      },
      closest(sel) { let c = el; while (c) { if (matchesSimple(c, sel)) return c; c = c.parentElement; } return null; },
      querySelector(sel) {
        if (sel.startsWith(":scope > ")) {
          const sub = sel.slice(9).trim();
          return el.children.find((c) => matchesSimple(c, sub)) || null;
        }
        return walkFind(el, (n) => matchesSimple(n, sel));
      },
      querySelectorAll(sel) {
        if (sel.startsWith(":scope > ")) {
          const sub = sel.slice(9).trim();
          return el.children.filter((c) => matchesSimple(c, sub));
        }
        return walkAll(el, (n) => matchesSimple(n, sel));
      },
      contains(o) { let c = o; while (c) { if (c === el) return true; c = c.parentNode; } return false; },
      matches(sel) { return matchesSimple(el, sel); },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
      after() {}, click() { el.dispatch("click"); }, scrollIntoView() {},
      showModal() { el.open = true; }, close() { el.open = false; },
      scrollTo(o) { scrollToCalls.push(o); if (o && typeof o.top === "number") el.scrollTop = o.top; },
      getBoundingClientRect() { return { top: 0, bottom: el.clientHeight, height: el.clientHeight, left: 0, right: el.clientWidth, width: el.clientWidth }; },
      focus() {}, blur() {},
    };
    el.classList = makeClassList(el);
    if (tagName === "TEMPLATE") el.content = { get children() { return el.children; } };
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }

  const els = new Map();
  const getEl = (sel) => {
    if (!els.has(sel)) {
      const e = makeEl(sel.startsWith("#") ? sel.slice(1) : sel);
      e.parentElement = makeEl(e.id + ":p");
      els.set(sel, e);
    }
    return els.get(sel);
  };
  const wdDrawer = getEl("#worker-drawer"); wdDrawer.hidden = false;
  const wdChat = getEl("#wd-chat");
  const wdThread = getEl("#wd-thread");
  const wdLive = getEl("#wd-live"); wdLive.hidden = true;
  wdChat.appendChild(wdThread);
  wdDrawer.appendChild(wdChat);

  const openedES = [];
  class FakeES {
    constructor(url) {
      this.url = url;
      this.readyState = 1;
      this.listeners = new Map();
      openedES.push(this);
    }
    addEventListener(type, fn) { if (!this.listeners.has(type)) this.listeners.set(type, new Set()); this.listeners.get(type).add(fn); }
    removeEventListener(type, fn) { this.listeners.get(type)?.delete(fn); }
    emit(type, payload) {
      const ev = { data: typeof payload === "string" ? payload : JSON.stringify(payload) };
      for (const fn of [...(this.listeners.get(type) || [])]) fn(ev);
    }
    close() { this.readyState = 2; }
  }
  FakeES.CLOSED = 2;
  const noop = () => {};
  const doc = {
    documentElement: getEl("#html"),
    head: makeEl("head", "HEAD"),
    body: getEl("#body"),
    activeElement: null,
    get hidden() { return docHidden; },
    get visibilityState() { return docHidden ? "hidden" : "visible"; },
    hasFocus: () => !docHidden,
    querySelector: (sel) => (sel.includes(".in-active-thread") ? null : getEl(sel)),
    querySelectorAll: () => [],
    createElement: (tag) => makeEl("", String(tag || "DIV").toUpperCase()),
    createTextNode: (t) => makeTextNode(t),
    addEventListener(t, fn) { if (!docListeners.has(t)) docListeners.set(t, new Set()); docListeners.get(t).add(fn); },
    removeEventListener(t, fn) { docListeners.get(t)?.delete(fn); },
    dispatch(t) { for (const fn of [...(docListeners.get(t) || [])]) fn({ type: t }); },
  };
  const ctx = {
    console,
    setTimeout: (fn, ms = 0) => { const id = timerSeq++; timers.set(id, { fn, due: nowMs + Math.max(0, Number(ms) || 0) }); return id; },
    clearTimeout: (id) => { timers.delete(id); },
    setInterval: () => 0, clearInterval: noop,
    requestAnimationFrame: (fn) => { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame: (id) => { rafQueue = rafQueue.filter((r) => r.id !== id); },
    queueMicrotask: (fn) => fn(),
    performance: { now: () => nowMs },
    innerWidth: 1280, innerHeight: 800, devicePixelRatio: 2,
    visualViewport: { height: 800, width: 1280, offsetTop: 0, scale: 1, addEventListener: noop, removeEventListener: noop },
    navigator: { userAgent: "Mozilla/5.0", platform: "MacIntel", language: "zh-CN", languages: ["zh-CN"], clipboard: { writeText: async () => {} } },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "" },
    history: { state: {}, replaceState: noop, pushState: noop },
    localStorage: { getItem: () => null, setItem: noop, removeItem: noop },
    sessionStorage: { getItem: () => null, setItem: noop, removeItem: noop },
    matchMedia: (q) => ({ matches: q.includes("prefers-reduced-motion: reduce") ? reducedMotion : false, addEventListener: noop }),
    getSelection: () => selectionObj,
    getComputedStyle: () => ({ opacity: "1", marginTop: "0px", marginBottom: "0px", getPropertyValue: () => "" }),
    CSS: { escape: (s) => String(s), supports: () => true },
    URL, URLSearchParams,
    Event: class { constructor(t) { this.type = t; } },
    HTMLElement: { prototype: {} }, HTMLDialogElement: { prototype: {} },
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: FakeES,
    fetch: async () => ({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ ok: true }), text: async () => "{}" }),
    addEventListener: noop, removeEventListener: noop, dispatchEvent: noop,
    document: doc,
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  const marker = "  boot();\n})();";
  let drawThreadCalls = 0;
  const instrumentedApp = appSrc
    .replace("function drawThread(", "function drawThread(")
    .replace("const wasChunking = !!el._chunking;", "globalThis.__onDrawThread?.(el); const wasChunking = !!el._chunking;")
    .replace(marker, [
      "  globalThis.__s60 = {",
      "    computeStreamPacerCps, advanceStreamPosSafely, computeStreamBirthSeedPos, splitSafeMarkdownStream,",
      "    commitAssistantStreamText, tryAppendPlainTailTextNode,",
      "    patchTableCardInPlace, patchCodeBlockInPlace, patchAssistantContentInPlace,",
      "    applyPatch, workerMsgsRawSig, drawThread, drawWdLive, stick,",
      "    startStreamBottomFollow, stepStreamBottomFollow, stopStreamBottomFollow,",
      "    flushThreadStreamPacer, cancelThreadStreamPacer, md, mdCache,",
      "    openWorkerDrawerStream, closeWorkerDrawerStream, resetWdChatStateOnly,",
      "    setWorkerLive: (paneId, name, status, ended = false) => {",
      "      activeWorkerKey = name; wdPaneId = ended ? '' : paneId; wdWorkerName = name; wdLastLive = null;",
      "      state = { ok: true, machines: [], agents: ended ? [] : [{ pane_id: paneId, name, kind: 'codex', status, is_agent: true }], shells: [] };",
      "      sup = { router: { alive: true, status: 'idle' }, entries: [], workers: [{ name, pane_id: paneId, kind: 'codex', status, task: 't', ended }] };",
      "    },",
      "  };",
      "})();",
    ].join("\n"));
  ctx.__onDrawThread = (el) => { if (el === wdThread) drawThreadCalls++; };
  vm.runInNewContext(instrumentedApp, ctx, { filename: "web/app.js" });

  const stepRAF = (frames = 1, dtMs = 16) => {
    for (let i = 0; i < frames; i++) {
      nowMs += dtMs;
      const batch = rafQueue.splice(0);
      for (const r of batch) r.fn(nowMs);
    }
  };
  return {
    T: ctx.__s60,
    wdThread,
    doc,
    makeEl,
    openedES,
    stepRAF,
    getDrawCalls: () => drawThreadCalls,
    resetDrawCalls: () => { drawThreadCalls = 0; },
    setNow: (ms) => { nowMs = ms; },
    setHidden: (v) => { docHidden = v; doc.dispatch("visibilitychange"); },
    setReduced: (v) => { reducedMotion = v; },
    setSelection: (s) => { selectionObj = s; },
    getScrollToCalls: () => scrollToCalls,
    clearScrollToCalls: () => { scrollToCalls = []; },
    pendingRAFCount: () => rafQueue.length,
  };
}

// ─── 1. P0 Streaming Pacer: two-tier adaptive CPS, birth seed & UTF-16 surrogate pair safety ───
{
  const E = createDomEnv();
  assert.equal(E.T.computeStreamPacerCps(5), 45, "small backlog clamps to min 45 chars/s");
  assert.equal(Math.round(E.T.computeStreamPacerCps(60)), 250, "60 chars / 0.24s = 250 chars/s");
  assert.equal(E.T.computeStreamPacerCps(300), 650, "normal tier clamps to max 650 chars/s");
  assert.equal(E.T.computeStreamPacerCps(1200), 650, "1200 backlog stays at normal tier ceiling 650 chars/s");
  assert.equal(E.T.computeStreamPacerCps(1400), 1400, "1200..6000 enters high-speed catchup tier (>= 1400 chars/s)");
  assert.equal(Math.round(E.T.computeStreamPacerCps(2400)), 2000, "high-speed tier scales adaptively by backlog/1.2s");
  assert.equal(E.T.computeStreamPacerCps(5000), 3200, "high-speed tier caps cleanly at 3200 chars/s");
  assert.equal(E.T.computeStreamPacerCps(800, true), 1400, "fastCatchup latch keeps smooth 1400 ceiling across 1200 boundary");

  // Surrogate pair boundary: "A🚀B" has length 4 ("A", high, low, "B"). Stepping 2 from 0 lands between high & low -> advances to 3!
  const emojiStr = "A\uD83D\uDE80B";
  assert.equal(emojiStr.length, 4);
  assert.equal(E.T.advanceStreamPosSafely(emojiStr, 0, 2), 3, "never split UTF-16 surrogate pair");
  assert.equal(emojiStr.slice(0, 3), "A\uD83D\uDE80");

  // Marks and links come whole: half of one shows as text.
  const marked = "标题\n## 小节\n- [链接](https://example.com/a)后\n| a | b |\n完";
  for (const [from, want] of [[2, "标题\n## "], [9, "标题\n## 小节\n- [链接](https://example.com/a)"], [marked.indexOf("|") - 1, "标题\n## 小节\n- [链接](https://example.com/a)后\n| a | b |\n"]]) {
    assert.equal(marked.slice(0, E.T.advanceStreamPosSafely(marked, from, 4)), want);
  }

  // Birth seed boundary checks: a word or two stays full, a line starts with its first few characters, safe block
  // splits cleanly, surrogate pair never split.
  assert.equal(E.T.computeStreamBirthSeedPos("短文本不触发出生平滑"), "短文本不触发出生平滑".length);
  assert.equal(E.T.computeStreamBirthSeedPos("一行话".repeat(20)), 8);
  const blockText = "## 排查结论\n\n本次排查共核验了三个核心模块，所有指标均已恢复正常且稳定性达标。\n\n### 详细说明\n\n" + "后续正文内容".repeat(40);
  const blockSeed = E.T.computeStreamBirthSeedPos(blockText);
  assert.equal(blockText.slice(0, blockSeed), "## 排查结论\n\n本次排查共核验了三个核心模块，所有指标均已恢复正常且稳定性达标。\n\n", "prefers first safe block boundary in [48..140]");
  const emojiLong = "甲".repeat(99) + "\uD83D\uDE80" + "乙".repeat(200);
  const emojiSeed = E.T.computeStreamBirthSeedPos(emojiLong);
  assert.equal(emojiSeed, 101, "birth seed never splits surrogate pair at char 99..100");
}

// ─── 2. P0 Plain-Text Tail TextNode Fast Path + Pacer lifecycle + instant converge triggers ───
{
  const E = createDomEnv();
  const th = E.wdThread;
  E.T.setWorkerLive("w1:p1", "wk-p0", "working");
  const initialMsgs = [
    { kind: "user", turn_id: "t1", text: "report" },
    { kind: "assistant", turn_id: "t1", text: "排查结论如下" },
  ];
  E.T.drawThread(initialMsgs, th);
  const asst = th.querySelector(".msg.assistant");
  const origP = asst.children[0];
  const origTN = origP.lastChild;
  assert.equal(origTN.nodeType, 3, "initial <p> ends with live TextNode");

  // Prefix-growing live working delta activates Streaming Pacer (NOT immediate dump).
  const msgGrow = [
    { kind: "user", turn_id: "t1", text: "report" },
    { kind: "assistant", turn_id: "t1", text: "排查结论如下，全部指标正常且运行顺滑。" },
  ];
  E.T.drawThread(msgGrow, th);
  assert.equal(asst.classList.contains("is-stream-pacing"), true, "pacer active class set");
  assert.ok(E.pendingRAFCount() > 0, "single rAF scheduled for pacer");
  assert.equal(origTN.nodeValue, "排查结论如下", "text has not jumped before first rAF tick");

  // Frame 1..3: plain text advances in-place inside exact same <p> and exact same TextNode!
  E.stepRAF(3, 16);
  assert.equal(asst.children[0], origP, "exact <p> DOM node kept alive during plain text fast path");
  assert.equal(origP.lastChild, origTN, "exact TextNode kept alive (selection-safe!)");
  assert.ok(origTN.nodeValue.length > "排查结论如下".length && origTN.nodeValue.length < msgGrow[1].text.length, "partial progressive reveal mid-stream");

  // Finish pacing -> converges cleanly and removes .is-stream-pacing.
  E.stepRAF(40, 16);
  assert.equal(origTN.nodeValue, msgGrow[1].text, "converged cleanly to exact target text");
  assert.equal(asst.classList.contains("is-stream-pacing"), false, ".is-stream-pacing cleared on settle");

  // Inline markdown syntax boundary (* closing **bold**) falls through cleanly to Markdown commit!
  E.T.drawThread([
    { kind: "user", turn_id: "t1", text: "report" },
    { kind: "assistant", turn_id: "t1", text: msgGrow[1].text + " **关键指标**" },
  ], th);
  E.stepRAF(30, 16);
  assert.ok(asst.innerHTML.includes("<strong>关键指标</strong>"), "inline Markdown syntax renders cleanly on boundary");

  // Trigger A: status working -> idle lets the last words be typed out, then draws the settled turn.
  const beforeIdle = msgGrow[1].text + " **关键指标**";
  E.T.drawThread([
    { kind: "user", turn_id: "t1", text: "report" },
    { kind: "assistant", turn_id: "t1", text: beforeIdle + " 这是末尾未吐完的总结文字。" },
  ], th);
  assert.equal(asst.classList.contains("is-stream-pacing"), true);
  E.T.drawWdLive({ status: "idle" });
  assert.equal(asst.classList.contains("is-stream-pacing"), true, "idle cuts no words short");
  E.stepRAF(40, 16);
  assert.equal(asst.classList.contains("is-stream-pacing"), false);
  assert.ok(asst.textContent.includes("这是末尾未吐完的总结文字。"), "zero trailing tail on idle transition");

  // Trigger B: document.hidden -> visibilitychange flushes immediately!
  E.T.setWorkerLive("w1:p1", "wk-p0", "working");
  E.T.drawThread([
    { kind: "user", turn_id: "t1", text: "report" },
    { kind: "assistant", turn_id: "t1", text: beforeIdle + " 这是末尾未吐完的总结文字。后台切走立即收敛。" },
  ], th);
  assert.equal(asst.classList.contains("is-stream-pacing"), true);
  E.setHidden(true);
  assert.equal(asst.classList.contains("is-stream-pacing"), false, "document.hidden immediately converges pacer");
  assert.ok(asst.textContent.includes("后台切走立即收敛。"), "hidden tab receives full text immediately");
  E.setHidden(false);

  // Trigger C1: 1200 < backlog <= 6000 enters high-speed catchup tier (progressive reveal, settles within ~1-3s)!
  const midBurst = "大段内容".repeat(350); // 1400 chars in (1200, 6000]
  const curTxt = beforeIdle + " 这是末尾未吐完的总结文字。后台切走立即收敛。";
  E.T.drawThread([
    { kind: "user", turn_id: "t1", text: "report" },
    { kind: "assistant", turn_id: "t1", text: curTxt + midBurst },
  ], th);
  assert.equal(asst.classList.contains("is-stream-pacing"), true, "1400-char backlog enters high-speed catchup pacing instead of hard snap");
  const lenBeforeFast = asst.textContent.length;
  E.stepRAF(5, 16);
  const lenMidFast = asst.textContent.length;
  assert.ok(lenMidFast > lenBeforeFast + 50 && lenMidFast < (curTxt + midBurst).length, "high-speed catchup advances briskly yet progressively");
  E.stepRAF(160, 16); // ~2.56s total
  assert.equal(asst.classList.contains("is-stream-pacing"), false, "1400-char catchup converges smoothly within ~2-3s");
  assert.ok(asst.textContent.endsWith("大段内容"), "1400-char catchup commits full text cleanly");

  // Trigger C2: backlog > 6000 still snaps immediately without pacing!
  const curAfterMid = curTxt + midBurst;
  const extremeBurst = "超长归档".repeat(1600); // 6400 chars > 6000
  E.T.drawThread([
    { kind: "user", turn_id: "t1", text: "report" },
    { kind: "assistant", turn_id: "t1", text: curAfterMid + extremeBurst },
  ], th);
  assert.equal(asst.classList.contains("is-stream-pacing"), false, "backlog > 6000 still snaps immediately without pacing");
  assert.ok(asst.textContent.endsWith("超长归档"), "extreme burst > 6000 committed directly");

  // Trigger D: prefers-reduced-motion: reduce outputs directly without pacing!
  E.setReduced(true);
  E.T.drawThread([
    { kind: "user", turn_id: "t1", text: "report" },
    { kind: "assistant", turn_id: "t1", text: curAfterMid + extremeBurst + " 减弱动态直出。" },
  ], th);
  assert.equal(asst.classList.contains("is-stream-pacing"), false, "reduced motion bypasses pacer");
  assert.ok(asst.textContent.includes("减弱动态直出。"), "reduced motion commits directly");
}

// ─── 2b. P0-A New-Segment Birth Pacing + Guards (>6000 snap, scrolled-up, hidden, reduced, idle flush) ───
{
  const E = createDomEnv();
  const th = E.wdThread;
  E.T.setWorkerLive("w1:p9", "wk-birth", "working");

  // Existing turn has user + completed tool step; final 1800-char report lands all at once as a brand-new reply segment!
  E.T.drawThread([
    { kind: "user", turn_id: "tb1", text: "请给出完整分析报告" },
    { kind: "tool", turn_id: "tb1", step_id: "s1", name: "read_file", status: "done", input: "README.md", output: "ok" },
  ], th);

  const longFinalReport = "## 核心分析结论\n\n本次排查完整梳理了流式渲染链路，定位到新段首帧整块落盘与大文本直出两类卡顿源。\n\n"
    + "详细改动说明与验证结果如下：".repeat(140) + " 全部验证收尾完成。"; // ~1900 chars
  E.T.drawThread([
    { kind: "user", turn_id: "tb1", text: "请给出完整分析报告" },
    { kind: "tool", turn_id: "tb1", step_id: "s1", name: "read_file", status: "done", input: "README.md", output: "ok" },
    { kind: "assistant", turn_id: "tb1", phase: "final", text: longFinalReport },
  ], th);

  const asst = th.querySelector(".msg.assistant");
  assert.ok(asst, "new trailing assistant reply mounted");
  assert.equal(asst.classList.contains("is-stream-pacing"), true, "new-born live reply (>120 chars) starts birth pacing immediately");
  assert.ok(asst.textContent.length >= 40 && asst.textContent.length < longFinalReport.length / 2, "birth pacing starts from seed prefix instead of dumping full 1900 chars");
  assert.ok(!asst.textContent.includes("全部验证收尾完成。"), "tail text not dumped on Frame 0");

  // Progressive reveal advances smoothly across rAF frames and converges within ~2.5s!
  const seedLen = asst.textContent.length;
  E.stepRAF(8, 16);
  assert.ok(asst.textContent.length > seedLen + 80 && asst.textContent.length < longFinalReport.length, "birth pacing advances progressively mid-stream");
  E.stepRAF(170, 16);
  assert.equal(asst.classList.contains("is-stream-pacing"), false, "birth pacing settles cleanly and removes .is-stream-pacing");
  assert.ok(asst.textContent.includes("全部验证收尾完成。"), "birth pacing reaches exact full report text");

  // Re-drawing the exact same already-seen segment MUST NOT replay birth pacing!
  E.T.drawThread([
    { kind: "user", turn_id: "tb1", text: "请给出完整分析报告" },
    { kind: "tool", turn_id: "tb1", step_id: "s1", name: "read_file", status: "done", input: "README.md", output: "ok" },
    { kind: "assistant", turn_id: "tb1", phase: "final", text: longFinalReport },
  ], th);
  assert.equal(asst.classList.contains("is-stream-pacing"), false, "already-seen segment never replays birth pacing");

  // Guard 1: Brand-new segment > 6000 chars snaps directly on birth (no pacing).
  const massiveReport = "超长报告内容".repeat(1100); // 6600 chars
  E.T.drawThread([
    { kind: "user", turn_id: "tb1", text: "请给出完整分析报告" },
    { kind: "assistant", turn_id: "tb1", phase: "final", text: longFinalReport },
    { kind: "user", turn_id: "tb2", text: "再来一份超长归档" },
    { kind: "assistant", turn_id: "tb2", phase: "final", text: massiveReport },
  ], th);
  const assts2 = th.querySelectorAll(".msg.assistant");
  const lastAsst2 = assts2[assts2.length - 1];
  assert.equal(lastAsst2.classList.contains("is-stream-pacing"), false, "new-born segment > 6000 chars snaps immediately");
  assert.equal(lastAsst2.textContent.length, massiveReport.length, "new-born > 6000 renders complete text synchronously");

  // Guard 2: Non-bottom reader (scrolled up) renders new segment directly without birth pacing.
  th.clientHeight = 400;
  th.scrollHeight = 2000;
  th.scrollTop = 100;
  th._trackedAtBottom = false;
  const scrolledReport = "回看期间新到达的长回复内容。".repeat(30); // ~420 chars
  E.T.drawThread([
    { kind: "user", turn_id: "tb1", text: "请给出完整分析报告" },
    { kind: "assistant", turn_id: "tb1", phase: "final", text: longFinalReport },
    { kind: "user", turn_id: "tb2", text: "再来一份超长归档" },
    { kind: "assistant", turn_id: "tb2", phase: "final", text: massiveReport },
    { kind: "user", turn_id: "tb3", text: "非贴底测试" },
    { kind: "assistant", turn_id: "tb3", phase: "final", text: scrolledReport },
  ], th);
  const assts3 = th.querySelectorAll(".msg.assistant");
  const lastAsst3 = assts3[assts3.length - 1];
  assert.equal(lastAsst3.classList.contains("is-stream-pacing"), false, "non-bottom reader never triggers birth pacing");
  assert.equal(lastAsst3.textContent.length, scrolledReport.length, "non-bottom reader sees complete segment directly");

  // Guard 3: Mid-birth visibilitychange (hidden) & idle transition immediately flush full text!
  th.scrollTop = th.scrollHeight - th.clientHeight;
  th._trackedAtBottom = true;
  const hiddenReport = "切后台测试长文本输出。".repeat(40) + " 后台收尾标记。";
  E.T.drawThread([
    { kind: "user", turn_id: "tb4", text: "切后台" },
    { kind: "assistant", turn_id: "tb4", phase: "final", text: hiddenReport },
  ], th);
  const hiddenAsst = th.querySelector(".msg.assistant");
  assert.equal(hiddenAsst.classList.contains("is-stream-pacing"), true, "tb4 starts birth pacing");
  E.setHidden(true);
  assert.equal(hiddenAsst.classList.contains("is-stream-pacing"), false, "document.hidden flushes birth pacer immediately");
  assert.ok(hiddenAsst.textContent.includes("后台收尾标记。"), "hidden tab receives full birth-paced text");
  E.setHidden(false);
}

// ─── 3. P0 History / Idle / Progressive / Cached load NEVER fake-types (even for 2000-char replies) ───
{
  const E = createDomEnv();
  const th = E.wdThread;
  const longHistText = "历史长报告段落内容，用于验证不假打字契约。".repeat(90); // ~1800 chars

  // 3a) Idle worker
  E.T.setWorkerLive("w2:p1", "wk-idle", "idle");
  E.T.drawThread([
    { kind: "user", turn_id: "t1", text: "old" },
    { kind: "assistant", turn_id: "t1", text: longHistText },
  ], th);
  let asst = th.querySelector(".msg.assistant");
  assert.equal(asst.classList.contains("is-stream-pacing"), false, "idle worker with 1800-char reply must never birth-pace");
  assert.equal(asst.textContent.length, longHistText.length, "idle worker renders full 1800-char reply synchronously");

  E.T.drawThread([
    { kind: "user", turn_id: "t1", text: "old" },
    { kind: "assistant", turn_id: "t1", text: longHistText + " 追加完整内容。" },
  ], th);
  asst = th.querySelector(".msg.assistant");
  assert.equal(asst.classList.contains("is-stream-pacing"), false, "idle worker append must never activate pacer");
  assert.ok(asst.textContent.includes("追加完整内容。"), "idle worker append renders synchronously");

  // 3b) Ended / history worker
  E.T.resetWdChatStateOnly();
  E.T.setWorkerLive("w2:p2", "wk-ended", "done", true);
  E.T.drawThread([
    { kind: "user", turn_id: "he1", text: "hist" },
    { kind: "assistant", turn_id: "he1", text: longHistText },
  ], th);
  asst = th.querySelector(".msg.assistant");
  assert.equal(asst.classList.contains("is-stream-pacing"), false, "ended/history worker must never activate birth pacing");
  assert.equal(asst.textContent.length, longHistText.length, "ended/history worker renders full text synchronously");

  // 3c) Live working progressive tail-window / cached prime (noBirthPace) also renders directly
  E.T.resetWdChatStateOnly();
  E.T.setWorkerLive("w2:p3", "wk-cache", "working");
  E.T.drawThread([
    { kind: "user", turn_id: "c1", text: "cached" },
    { kind: "assistant", turn_id: "c1", text: longHistText },
  ], th, undefined, { noBirthPace: true });
  asst = th.querySelector(".msg.assistant");
  assert.equal(asst.classList.contains("is-stream-pacing"), false, "cached warm mount (noBirthPace) never fake-types");
  assert.equal(asst.textContent.length, longHistText.length, "cached warm mount renders full text synchronously");
}

// ─── 4. P0 Damped rAF Bottom-Follow Scroll (zero scrollTo smooth restarts + user scroll escape) ───
{
  const E = createDomEnv();
  const th = E.wdThread;
  th.clientHeight = 400;
  th.scrollHeight = 1000;
  th.scrollTop = 500; // gap = 100px
  E.clearScrollToCalls();

  E.T.startStreamBottomFollow(th);
  assert.equal(E.getScrollToCalls().length, 0, "streaming follow must NEVER call scrollTo({behavior:'smooth'})");

  // Frame 1: gap=100 -> step ceil(100 * 0.35) = 35 -> scrollTop = 535
  E.stepRAF(1, 16);
  assert.equal(th.scrollTop, 535, "frame 1 damped step = +ceil(100 * 0.35) = 535");
  // Frame 2: gap=65 -> step ceil(65 * 0.35) = 23 -> scrollTop = 558
  E.stepRAF(1, 16);
  assert.equal(th.scrollTop, 558, "frame 2 damped step = +ceil(65 * 0.35) = 558");

  // Run remaining frames -> snaps cleanly to 600 (gap <= 2px snaps exact bottom)
  E.stepRAF(15, 16);
  assert.equal(th.scrollTop, 600, "damped follow snaps cleanly to exact bottom");
  assert.equal(E.getScrollToCalls().length, 0, "zero scrollTo smooth calls across entire damped follow");

  // User wheel gesture immediately aborts follow and never fights back!
  th.scrollHeight = 1200;
  E.T.startStreamBottomFollow(th);
  th.dispatch("wheel");
  const stAfterWheel = th.scrollTop;
  E.stepRAF(5, 16);
  assert.equal(th.scrollTop, stAfterWheel, "user gesture immediately aborts damped bottom-follow");
}

// ─── 5. P1 Frontend applyPatch O(1) append_text & deterministic O(1) workerMsgsRawSig ───
{
  const E = createDomEnv();
  const th = E.wdThread;
  const initMsgs = [];
  for (let i = 0; i < 59; i++) initMsgs.push({ kind: "assistant", turn_id: "t" + i, text: "msg-" + i });
  initMsgs.push({ kind: "assistant", turn_id: "t59", text: "Hello" });

  const after0 = E.T.applyPatch(th, { base: 0, from: 0, msgs: initMsgs, earlier: 0 });
  const origMsg0 = th._msgs[0];
  const sigBefore = E.T.workerMsgsRawSig(after0, 0, null);

  const after1 = E.T.applyPatch(th, { base: 0, from: 59, pos: 59, append_text: " world!", earlier: 0 });
  assert.equal(th._msgs[0], origMsg0, "unchanged leading messages keep exact object identity on delta patch");
  assert.equal(after1[59].text, "Hello world!", "append_text concatenated in O(1)");
  const sigDelta = E.T.workerMsgsRawSig(after1, 0, null);
  assert.notEqual(sigDelta, sigBefore, "signature updates on append_text");

  // Freshly JSON-parsed full array must yield the BIT-FOR-BIT IDENTICAL signature!
  const freshlyParsed = JSON.parse(JSON.stringify(after1));
  const sigFresh = E.T.workerMsgsRawSig(freshlyParsed, 0, null);
  assert.equal(sigDelta, sigFresh, "incremental delta dual-hash signature MUST equal fresh full-parse signature");
}

// ─── 6. P2 splitSafeMarkdownStream boundary safety ───
{
  const E = createDomEnv();
  const split = E.T.splitSafeMarkdownStream;

  // Normal paragraphs split at \n\n
  const s1 = split("Para 1\n\nPara 2\n\nTail");
  assert.equal(s1.frozenPrefix, "Para 1\n\nPara 2\n\n");
  assert.equal(s1.activeTail, "Tail");
  assert.equal(s1.openFence, null);

  const FENCE = String.fromCharCode(96, 96, 96);
  // Unclosed code fence with internal blank line MUST NOT split inside fence
  const fenceOpen = "Intro\n\n" + FENCE + "js\nfunction a() {\n\n  return 1;\n";
  const s2 = split(fenceOpen);
  assert.equal(s2.frozenPrefix, "Intro\n\n", "freezes before open fence, never inside it");
  assert.ok(s2.activeTail.startsWith(FENCE + "js\n"), "unclosed fence stays in activeTail");
  assert.ok(s2.openFence && s2.openFence.ch === String.fromCharCode(96) && s2.openFence.len === 3, "openFence detected");

  // Unclosed display math $$ with blank line stays in activeTail
  const mathOpen = "Intro\n\n$$\na = 1\n\nb = 2";
  const s3 = split(mathOpen);
  assert.equal(s3.frozenPrefix, "Intro\n\n", "never splits inside unclosed $$ math block");
  assert.ok(s3.activeTail.startsWith("$$"));

  // Unclosed <details> with internal blank line stays in activeTail
  const detOpen = "Intro\n\n<details>\n<summary>More</summary>\n\nBody line\n\nMore body";
  const s4 = split(detOpen);
  assert.equal(s4.frozenPrefix, "Intro\n\n", "never splits inside unclosed <details>");
  assert.ok(s4.activeTail.startsWith("<details>"));

  // Closed <details> freezes once followed by \n\n
  const detClosed = detOpen + "\n</details>\n\nAfter";
  const s5 = split(detClosed);
  assert.equal(s5.activeTail, "After", "closed <details> freezes cleanly after \\n\\n");

  // Active streaming table stays in activeTail until \n\n closes it
  const tblOpen = "Intro\n\n| A | B |\n| --- | --- |\n| 1 | 2 |\n| 3 | 4";
  const s6 = split(tblOpen);
  assert.equal(s6.frozenPrefix, "Intro\n\n");
  assert.equal(s6.inTable, true);
  const s7 = split(tblOpen + " |\n\nDone");
  assert.equal(s7.activeTail, "Done", "completed table freezes after \\n\\n");
}

// ─── 7. P2 Frozen Prefix Immutability + mdCache Zero Pollution + In-Place Open Code & Table ───
{
  const E = createDomEnv();
  const asst = E.makeEl("", "DIV");
  asst.className = "msg assistant";
  E.T.mdCache.clear();

  const FENCE = String.fromCharCode(96, 96, 96);
  const p1 = "第一段已完成。\n\n第二段已完成。\n\n";
  // Step 1: stream open code block after frozen paragraphs
  const codeHead = FENCE + "js\nconst a = 1;\n";
  E.T.commitAssistantStreamText(asst, p1 + codeHead, { streaming: true, animateNew: false });
  assert.equal(E.T.mdCache.size, 0, "streaming intermediate states MUST NOT pollute mdCache");
  const frozenP0 = asst.children[0];
  const frozenP1 = asst.children[1];
  const codeCard = asst.children[2];
  assert.equal(codeCard.getAttribute("data-stream-open-fence"), "1", "unclosed streaming code block marked open");
  const codeEl = codeCard.querySelector("code");

  // Step 2: append code lines in-place via tail TextNode fast path (zero rebuild of .md-code!)
  const rCodeFast = E.T.commitAssistantStreamText(asst, p1 + codeHead + "const b = 2;\n", { streaming: true, animateNew: false });
  assert.equal(rCodeFast.fastPath, true, "open code block line append hits O(1) TextNode fast path");
  assert.equal(asst.children[0], frozenP0, "frozen paragraph 0 untouched");
  assert.equal(asst.children[1], frozenP1, "frozen paragraph 1 untouched");
  assert.equal(asst.children[2], codeCard, "open .md-code wrapper stays alive in-place");
  assert.ok(codeEl.textContent.includes("const b = 2;"), "<code> text updated in-place");
  assert.equal(E.T.mdCache.size, 0, "still zero mdCache entries during streaming");

  // Step 3: throttled highlight respects active user selection inside <code>!
  E.setSelection({ isCollapsed: false, rangeCount: 1, containsNode: (n) => n === codeEl });
  E.setNow(2000);
  E.T.commitAssistantStreamText(asst, p1 + codeHead + "const b = 2;\nconst c = 3;", { streaming: true, animateNew: false });
  assert.equal(codeEl.children.length, 0, "active selection inside <code> suppresses throttled highlight innerHTML swap");

  // Clear selection -> throttled highlight runs cleanly in-place!
  E.setSelection({ isCollapsed: true, rangeCount: 0, containsNode: () => false });
  E.setNow(2500);
  E.T.commitAssistantStreamText(asst, p1 + codeHead + "const b = 2;\nconst c = 3;\nconst d = 4;", { streaming: true, animateNew: false });
  assert.ok(codeEl.innerHTML.includes("hl-k"), "throttled syntax highlight applies when no selection");
  assert.equal(asst.children[2], codeCard, "throttled highlight keeps .md-code wrapper intact");

  // Step 4: close code block and start streaming a Markdown table!
  const closedCode = p1 + codeHead + "const b = 2;\nconst c = 3;\nconst d = 4;\n" + FENCE + "\n\n";
  const tbl1 = "| Col | Val |\n| --- | --- |\n| r1 | 10 |";
  E.T.commitAssistantStreamText(asst, closedCode + tbl1, { streaming: true, animateNew: false });
  assert.equal(asst.children[0], frozenP0, "frozen P0 still identical");
  assert.equal(asst.children[1], frozenP1, "frozen P1 still identical");
  assert.equal(asst.children[2].getAttribute("data-stream-open-fence"), null, "closed code block finalized");
  const tblCard = asst.children[3];
  assert.ok(tblCard.classList.contains("md-table-card"), "table card mounted at tail");
  const tblScroller = tblCard.querySelector(".md-table");
  tblScroller.scrollLeft = 42;
  const row0 = tblCard.querySelector("tbody").children[0];

  // Step 5: stream new row + partial cell update into table -> IN-PLACE tbody update (zero rebuild!)
  const tbl2 = tbl1 + "\n| r2 | 20", dirtyNodes = [];
  tblCard._richHydrated = true;
  E.T.commitAssistantStreamText(asst, closedCode + tbl2, { streaming: true, animateNew: false, dirtyNodes });
  assert.equal(asst.children[3], tblCard, "streaming table keeps exact .md-table-card DOM node alive");
  assert.equal(tblCard.querySelector(".md-table").scrollLeft, 42, "streaming table preserves horizontal scrollLeft");
  assert.equal(tblCard.querySelector("tbody").children[0], row0, "completed table row 0 stays untouched");
  const row1 = tblCard.querySelector("tbody").children[1];
  assert.ok(row1, "new table row 1 appended in-place");
  assert.ok(dirtyNodes.includes(row1), "a row added to a hydrated table is hydrated too");
  assert.ok(!dirtyNodes.includes(tblCard.querySelector("thead")), "an unchanged header is left alone");

  const tbl3 = tbl1 + "\n| r2 | 205 |";
  E.T.commitAssistantStreamText(asst, closedCode + tbl3, { streaming: true, animateNew: false, dirtyNodes });
  assert.ok(dirtyNodes.includes(row1.children[1]), "and so is a cell it changes");
  assert.equal(asst.children[3], tblCard, "cell update keeps exact .md-table-card node alive");
  assert.equal(tblCard.querySelector("tbody").children[1], row1, "trailing row updated cell-by-cell in-place");
  assert.ok(row1.textContent.includes("205"), "updated cell value reflected");
  assert.equal(E.T.mdCache.size, 0, "zero mdCache pollution across entire streaming report");

  // Step 6: Final settled commit caches completed report once in mdCache!
  E.T.commitAssistantStreamText(asst, closedCode + tbl3, { streaming: false });
  assert.equal(E.T.mdCache.size, 1, "settled final report caches cleanly once in mdCache");
}

// ─── 7b. Quote copy source follows the in-place quote tail fast path ───
{
  const E = createDomEnv();
  const asst = E.makeEl("", "DIV");
  asst.className = "msg assistant";
  E.T.commitAssistantStreamText(asst, "前文\n\n> 第一", { streaming: true, animateNew: false });
  const quote = asst.children[1];
  const r = E.T.commitAssistantStreamText(asst, "前文\n\n> 第一行引用", { streaming: true, animateNew: false });
  assert.equal(r.fastPath, true, "quote tail append still hits the TextNode fast path");
  assert.equal(asst.children[1], quote, "quote node stays in place");
  assert.equal(quote.dataset.quoteSrc, "第一行引用", "copy source tracks streamed quote text");
}

// ─── 8. P1-C Worker Drawer Same-Frame Multi-Patch rAF Coalescing + Gate Fallbacks ───
{
  const E = createDomEnv();
  const th = E.wdThread;
  E.T.setWorkerLive("w8:p1", "wk-coalesce", "working");
  E.T.openWorkerDrawerStream();
  const es = E.openedES[E.openedES.length - 1];
  assert.ok(es, "worker drawer opened SSE stream");
  E.resetDrawCalls();

  // Emit 3 SSE patches synchronously in the same frame: 1 snapshot + 2 append_text deltas.
  es.emit("patch", {
    base: 0, from: 0, earlier: 0,
    msgs: [
      { kind: "user", turn_id: "tc1", text: "start" },
      { kind: "assistant", turn_id: "tc1", text: "第一段" },
    ],
  });
  es.emit("patch", { base: 0, from: 1, pos: 1, append_text: "，第二段", earlier: 0 });
  es.emit("patch", { base: 0, from: 1, pos: 1, append_text: "，第三段。", earlier: 0 });

  // _msgs updated immediately in O(1), while drawThread is coalesced into a single rAF!
  assert.equal(th._msgs.length, 2, "applyPatch immediately updates _msgs");
  assert.equal(th._msgs[1].text, "第一段，第二段，第三段。", "all 3 same-frame patches reflected in _msgs synchronously");
  assert.equal(E.getDrawCalls(), 0, "same-frame patches defer drawThread to rAF");

  E.stepRAF(1, 16);
  assert.equal(E.getDrawCalls(), 1, "3 same-frame SSE patches coalesce into strictly 1 drawThread call");
  assert.ok(th.textContent.includes("第一段，第二段，第三段。"), "single coalesced draw commits combined patch text");

  // Subsequent burst of 4 append_text deltas in the same frame also triggers strictly 1 drawThread -> pacer feed!
  es.emit("patch", { base: 0, from: 1, pos: 1, append_text: " A", earlier: 0 });
  es.emit("patch", { base: 0, from: 1, pos: 1, append_text: " B", earlier: 0 });
  es.emit("patch", { base: 0, from: 1, pos: 1, append_text: " C", earlier: 0 });
  es.emit("patch", { base: 0, from: 1, pos: 1, append_text: " D", earlier: 0 });
  assert.equal(th._msgs[1].text, "第一段，第二段，第三段。 A B C D", "4 delta patches immediately merged into _msgs");
  assert.equal(E.getDrawCalls(), 1, "no synchronous redraw during second burst");
  E.stepRAF(1, 16);
  assert.equal(E.getDrawCalls(), 2, "4 same-frame delta patches coalesce into strictly 1 drawThread call");

  // Gate fallback 1: live idle arrives while a patch rAF is still pending -> its draw does not wait for it, and the
  // last words are typed out before the turn settles.
  es.emit("patch", { base: 0, from: 1, pos: 1, append_text: " 终稿收尾！", earlier: 0 });
  assert.equal(E.getDrawCalls(), 2, "pending patch queued before live idle");
  es.emit("live", { status: "idle" });
  assert.ok(E.getDrawCalls() >= 3, "live idle flushes pending patch draw immediately");
  E.stepRAF(40, 16);
  assert.ok(th.textContent.includes("终稿收尾！"), "zero trailing tail lost when live idle precedes rAF");
  const callsAfterIdle = E.getDrawCalls();

  // Gate fallback 2: document.hidden falls back synchronously without waiting for throttled rAF.
  E.setHidden(true);
  es.emit("patch", { base: 0, from: 1, pos: 1, append_text: " 后台直出。", earlier: 0 });
  assert.equal(E.getDrawCalls(), callsAfterIdle + 1, "document.hidden sync-gate draws immediately");
  assert.ok(th.textContent.includes("后台直出。"), "hidden tab receives patch synchronously");
  E.setHidden(false);

  // Gate fallback 3: reset cancels stale pending patch rAF cleanly.
  es.emit("patch", { base: 0, from: 1, pos: 1, append_text: " 过期文本", earlier: 0 });
  es.emit("reset", {});
  E.stepRAF(1, 16);
  assert.equal(E.getDrawCalls(), callsAfterIdle + 1, "reset cancels queued patch rAF so stale text never draws");
  E.T.closeWorkerDrawerStream();
}

console.log("ALL_WORKER_STREAM_60FPS_TESTS_OK");
`
	out, err := runNodeTestWithTimeout(t, 20*time.Second, "", jsTest, root)
	if err != nil {
		t.Fatalf("worker_stream_60fps JS tests failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL_WORKER_STREAM_60FPS_TESTS_OK") {
		t.Fatalf("missing success sentinel: %s", string(out))
	}
}
