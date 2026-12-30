package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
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

type streamChatMockHerdr struct {
	mu             sync.Mutex
	kind           string
	status         string
	cwd            string
	session        map[string]any // agent_session, if any
	screen         string
	title          string
	agentGetCalls  int
	detectionCalls int
	readErr        error
}

func (m *streamChatMockHerdr) setStatus(st string) {
	m.mu.Lock()
	m.status = st
	m.mu.Unlock()
}

func (m *streamChatMockHerdr) counts() (agentGets, detections int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.agentGetCalls, m.detectionCalls
}

func (m *streamChatMockHerdr) conn() *herdrConn {
	return &herdrConn{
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
				res, herr := m.handle(req.Method, req.Params)
				env := map[string]any{"id": req.ID}
				if herr != nil {
					if he, ok := herr.(*HerdrError); ok {
						env["error"] = he
					} else {
						return
					}
				} else {
					env["result"] = res
				}
				b, _ := json.Marshal(env)
				_, _ = c2.Write(append(b, '\n'))
			}()
			return c1, nil
		},
	}
}

func (m *streamChatMockHerdr) handle(method string, params map[string]any) (any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch method {
	case "agent.get":
		m.agentGetCalls++
		return map[string]any{
			"agent": map[string]any{
				"name":          "wk-stream",
				"agent":         m.kind,
				"agent_status":  m.status,
				"cwd":           m.cwd,
				"agent_session": m.session,

				"terminal_title_stripped": m.title,
			},
		}, nil
	case "pane.read":
		if m.readErr != nil {
			return nil, m.readErr
		}
		source, _ := params["source"].(string)
		if source == "detection" {
			m.detectionCalls++
		}
		return map[string]any{
			"read": map[string]any{
				"text":     m.screen,
				"revision": 1,
			},
		}, nil
	default:
		return map[string]any{"ok": true}, nil
	}
}

func TestStreamChatDualCadence100msWorkingAnd700msIdle(t *testing.T) {
	dir := t.TempDir()
	paneID := "w1:p1"
	logPath := filepath.Join(dir, "sess-stream.jsonl")

	appendLine := func(entry acpLogEntry) {
		t.Helper()
		b, err := json.Marshal(entry)
		if err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(append(b, '\n')); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}

	appendLine(acpLogEntry{Type: "user", Text: "stream fast"})
	appendLine(acpLogEntry{Type: "assistant_chunk", ID: "msg-1-1", Text: "A"})

	mock := &streamChatMockHerdr{
		kind:   "cursor",
		status: "working",
		cwd:    dir,
		screen: "Thinking…",
	}
	h := &Herdr{
		local:      &Machine{ID: "", Name: "hub", Home: dir, Local: true, Online: true, Agents: []string{"cursor"}, conn: mock.conn()},
		remote:     map[string]*Machine{},
		names:      map[string]string{},
		named:      map[string]string{},
		runs:       map[string][2]string{},
		asks:       map[string]askCheck{},
		lastListOK: map[string]bool{"": true},
	}
	srv := &Server{
		herdr: h,
		token: "test-tok",
		home:  dir,
		web:   fstest.MapFS{},
	}
	td := srv.bridgeTranscriptDir("cursor")
	if err := os.MkdirAll(td, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeACPPaneMeta(td, acpPaneMeta{PaneID: paneID, SessionID: "s-stream", Path: logPath}); err != nil {
		t.Fatal(err)
	}

	handlerDone := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/panes/{id}/chat", func(w http.ResponseWriter, r *http.Request) {
		defer close(handlerDone)
		srv.streamChat(w, r)
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/panes/"+paneID+"/chat", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	type sseMsg struct {
		event string
		data  string
		at    time.Time
	}
	evCh := make(chan sseMsg, 64)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		var evName string
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "event: ") {
				evName = strings.TrimPrefix(line, "event: ")
			} else if strings.HasPrefix(line, "data: ") {
				evCh <- sseMsg{event: evName, data: strings.TrimPrefix(line, "data: "), at: time.Now()}
				evName = ""
			}
		}
	}()

	waitEvent := func(wantEv string, pred func(string) bool, timeout time.Duration) sseMsg {
		t.Helper()
		deadline := time.NewTimer(timeout)
		defer deadline.Stop()
		for {
			select {
			case ev := <-evCh:
				if ev.event == wantEv && (pred == nil || pred(ev.data)) {
					return ev
				}
			case <-deadline.C:
				t.Fatalf("timed out after %v waiting for SSE event %q", timeout, wantEv)
			}
		}
	}

	// 1. Initial full poll emits initial patch ("A") and live working status.
	waitEvent("patch", func(d string) bool { return strings.Contains(d, `"text":"A"`) }, 2*time.Second)
	liveInit := waitEvent("live", func(d string) bool { return strings.Contains(d, `"status":"working"`) }, 2*time.Second)
	poll1At := liveInit.at

	gets0, dets0 := mock.counts()
	if gets0 != 1 || dets0 != 1 {
		t.Fatalf("initial RPC counts = (agent.get=%d, detection=%d), want (1, 1)", gets0, dets0)
	}

	// 2. While working with transcript active, incremental writes push as compact
	// append_text deltas within the ~36ms fast cadence without re-invoking agent.get
	// or detection before the 700ms slow cadence.
	appendAt1 := time.Now()
	appendLine(acpLogEntry{Type: "assistant_chunk", ID: "msg-1-1", Text: "B"})
	evB := waitEvent("patch", func(d string) bool { return strings.Contains(d, `"append_text":"B"`) }, 300*time.Millisecond)
	if strings.Contains(evB.data, `"msgs"`) {
		t.Fatalf("append-only delta patch should omit msgs payload, got %s", evB.data)
	}
	if lat := evB.at.Sub(appendAt1); lat >= 300*time.Millisecond {
		t.Fatalf("chunk B latency = %v, want < 300ms (~36ms fast cadence)", lat)
	}

	appendAt2 := time.Now()
	appendLine(acpLogEntry{Type: "assistant_chunk", ID: "msg-1-1", Text: "C"})
	evC := waitEvent("patch", func(d string) bool { return strings.Contains(d, `"append_text":"C"`) }, 300*time.Millisecond)
	if lat := evC.at.Sub(appendAt2); lat >= 300*time.Millisecond {
		t.Fatalf("chunk C latency = %v, want < 300ms (~36ms fast cadence)", lat)
	}

	if elapsed := time.Since(poll1At); elapsed < 600*time.Millisecond {
		getsFast, detsFast := mock.counts()
		if getsFast != 1 || detsFast != 1 {
			t.Fatalf("fast ticks must not call herdr RPCs before 700ms (elapsed=%v): agent.get=%d detection=%d", elapsed, getsFast, detsFast)
		}
	}

	// 3. Transition to idle + trailing write flushes both final text and idle meta/live,
	// and the 1.5s write keepalive window keeps fast cadence right after working -> idle.
	mock.setStatus("idle")
	keptUntil := time.Now().Add(streamChatWriteKeepalive)
	appendLine(acpLogEntry{Type: "assistant_chunk", ID: "msg-1-1", Text: "D"})
	waitEvent("patch", func(d string) bool { return strings.Contains(d, `"append_text":"D"`) }, 500*time.Millisecond)
	waitEvent("live", func(d string) bool { return strings.Contains(d, `"status":"idle"`) }, 1500*time.Millisecond)

	getsIdle, _ := mock.counts()
	if getsIdle < 2 {
		t.Fatalf("expected slow poll to refresh agent.get on working->idle, got %d", getsIdle)
	}

	// 3b. Immediate post-idle tail write inside the 1.5s keepalive window still flushes fast, well before the 700ms cadence;
	// a busy machine may only get here once the window is over.
	appendTailAt := time.Now()
	appendLine(acpLogEntry{Type: "assistant_chunk", ID: "msg-1-1", Text: "E"})
	evE := waitEvent("patch", func(d string) bool { return strings.Contains(d, `"append_text":"E"`) }, 1600*time.Millisecond)
	if lat := evE.at.Sub(appendTailAt); lat >= 600*time.Millisecond && appendTailAt.Before(keptUntil.Add(-300*time.Millisecond)) {
		t.Fatalf("post-idle tail write within 1.5s keepalive took %v, want fast flush", lat)
	}

	// 4. After the 1.5s write keepalive window expires while idle, cadence settles back to 700ms.
	time.Sleep(streamChatWriteKeepalive + 200*time.Millisecond)
	appendIdleAt := time.Now()
	appendLine(acpLogEntry{Type: "assistant_chunk", ID: "msg-1-1", Text: "F"})
	evF := waitEvent("patch", func(d string) bool { return strings.Contains(d, `"append_text":"F"`) }, 1600*time.Millisecond)
	if lat := evF.at.Sub(appendIdleAt); lat < 250*time.Millisecond {
		t.Fatalf("settled idle patch arrived too early (%v); idle cadence should return to ~700ms after keepalive", lat)
	}

	// 5. Client disconnect cleanly exits streamChat without leaking timers or goroutines.
	cancel()
	select {
	case <-handlerDone:
	case <-time.After(1 * time.Second):
		t.Fatal("streamChat handler did not exit promptly after context cancel")
	}
}

func TestACPBridgeEmptyMessageIDSegmentFallback(t *testing.T) {
	t.Parallel()

	t.Run("consecutive_empty_message_id_merges_into_single_bubble", func(t *testing.T) {
		tmp := t.TempDir()
		lp := filepath.Join(tmp, "empty-mid-merge.jsonl")
		f, err := os.OpenFile(lp, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		var ptyOut bytes.Buffer
		b := &acpBridge{
			provider:   cursorProvider{},
			stdout:     &ptyOut,
			logPath:    lp,
			logFile:    f,
			toolTitles: map[string]string{},
			turnSeq:    1,
		}
		sendUpd := func(upd map[string]any) {
			raw, _ := json.Marshal(map[string]any{"sessionId": "s1", "update": upd})
			b.handleNotification(rpcFrame{Method: "session/update", Params: raw})
		}

		b.appendLog(acpLogEntry{Type: "user", Text: "hello"})
		// Omit messageId, pass empty string, and pass whitespace-only messageId.
		sendUpd(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Hello, "}})
		sendUpd(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "", "content": map[string]any{"type": "text", "text": "streaming "}})
		sendUpd(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "   ", "content": map[string]any{"type": "text", "text": "world!"}})
		_ = f.Close()

		rawLines, err := os.ReadFile(lp)
		if err != nil {
			t.Fatal(err)
		}
		var chunkIDs []string
		for _, ln := range strings.Split(strings.TrimSpace(string(rawLines)), "\n") {
			var e acpLogEntry
			if err := json.Unmarshal([]byte(ln), &e); err != nil {
				t.Fatal(err)
			}
			if e.Type == "assistant_chunk" {
				chunkIDs = append(chunkIDs, e.ID)
			}
		}
		if len(chunkIDs) != 3 {
			t.Fatalf("got %d assistant_chunk lines, want 3", len(chunkIDs))
		}
		if chunkIDs[0] != "msg-1-1" || chunkIDs[1] != "msg-1-1" || chunkIDs[2] != "msg-1-1" {
			t.Fatalf("assistant_chunk IDs = %v, want all msg-1-1", chunkIDs)
		}

		tr := newTranscript(lp, "acp")
		tr.update()
		msgs := tr.view()
		if len(msgs) != 2 {
			t.Fatalf("got %d messages (%+v), want 2 (1 user + 1 merged assistant)", len(msgs), msgs)
		}
		if msgs[1].Kind != "assistant" || msgs[1].Text != "Hello, streaming world!" {
			t.Fatalf("merged assistant msg = %+v", msgs[1])
		}
		if ptyOut.String() != "Hello, streaming world!" {
			t.Fatalf("pty stdout = %q, want %q", ptyOut.String(), "Hello, streaming world!")
		}
	})

	t.Run("empty_message_id_splits_at_tool_thought_explicit_id_and_user_boundaries", func(t *testing.T) {
		tmp := t.TempDir()
		lp := filepath.Join(tmp, "empty-mid-boundaries.jsonl")
		f, err := os.OpenFile(lp, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		var ptyOut bytes.Buffer
		b := &acpBridge{
			provider:   cursorProvider{},
			stdout:     &ptyOut,
			logPath:    lp,
			logFile:    f,
			toolTitles: map[string]string{},
			turnSeq:    1,
		}
		sendUpd := func(upd map[string]any) {
			raw, _ := json.Marshal(map[string]any{"sessionId": "s2", "update": upd})
			b.handleNotification(rpcFrame{Method: "session/update", Params: raw})
		}

		b.appendLog(acpLogEntry{Type: "user", Text: "run checks"})
		// Segment 1 (no messageId) -> msg-1-1
		sendUpd(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Checking "}})
		sendUpd(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "files."}})
		// Tool call resets curMsgID
		sendUpd(map[string]any{"sessionUpdate": "tool_call", "toolCallId": "tc-1", "title": "Read file", "kind": "read", "status": "completed"})
		// Segment 2 (no messageId) -> msg-1-2
		sendUpd(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Found "}})
		sendUpd(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "issue."}})
		// Thought resets curMsgID
		sendUpd(map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "Double check."}})
		// Segment 3 (no messageId) -> msg-1-3
		sendUpd(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Confirmed."}})
		// Explicit upstream messageId is preserved verbatim and resets curMsgID
		sendUpd(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "ext-9", "content": map[string]any{"type": "text", "text": "Part A"}})
		sendUpd(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": "ext-9", "content": map[string]any{"type": "text", "text": "+B"}})
		// Next empty messageId gets fresh msg-1-4 (never merges back into msg-1-3)
		sendUpd(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Tail."}})
		// Replayed chunk while skipReplayLog=true must not write or leak state
		b.skipReplayLog = true
		sendUpd(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "replayed-skip"}})
		b.skipReplayLog = false
		// User chunk boundary resets curMsgID
		sendUpd(map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": "next turn"}})
		sendUpd(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "Turn 2 reply."}})
		_ = f.Close()

		rawLines, err := os.ReadFile(lp)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(rawLines), "replayed-skip") {
			t.Fatal("skipReplayLog failed to suppress replayed assistant_chunk")
		}
		var gotIDs []string
		for _, ln := range strings.Split(strings.TrimSpace(string(rawLines)), "\n") {
			var e acpLogEntry
			if err := json.Unmarshal([]byte(ln), &e); err != nil {
				t.Fatal(err)
			}
			if e.Type == "assistant_chunk" {
				gotIDs = append(gotIDs, e.ID)
			}
		}
		wantIDs := []string{"msg-1-1", "msg-1-1", "msg-1-2", "msg-1-2", "msg-1-3", "ext-9", "ext-9", "msg-1-4", "msg-1-5"}
		if strings.Join(gotIDs, ",") != strings.Join(wantIDs, ",") {
			t.Fatalf("assistant_chunk IDs = %v, want %v", gotIDs, wantIDs)
		}

		tr := newTranscript(lp, "acp")
		tr.update()
		var assistants []string
		for _, m := range tr.view() {
			if m.Kind == "assistant" {
				assistants = append(assistants, m.Text+"|"+m.Phase)
			}
		}
		wantAssistants := []string{
			"Checking files.|interim",
			"Found issue.|",
			"Confirmed.|",
			"Part A+B|",
			"Tail.|",
			"Turn 2 reply.|",
		}
		if strings.Join(assistants, " ; ") != strings.Join(wantAssistants, " ; ") {
			t.Fatalf("assistant bubbles = %v, want %v", assistants, wantAssistants)
		}
	})
}

func TestDrawThreadIncrementalAssistantHydration(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const root = process.argv[1];
const i18nSrc = fs.readFileSync(path.join(root, "web/i18n.js"), "utf8");
const appSrc = require(path.resolve(root, "scripts/web-bundle.cjs")).readWebAppJS(root);

{
  const name = "web/app.js", src = appSrc;
  assert.ok(src.includes("function patchAssistantContentInPlace("), name + " must define patchAssistantContentInPlace");
  assert.ok(src.includes("function hydrateRichNodes("), name + " must define hydrateRichNodes");
}

function createHarness() {
  const noop = () => {};
  let queryCounts = new WeakMap();
  let querySelectors = new WeakMap();
  const incQuery = (el, sel) => {
    queryCounts.set(el, (queryCounts.get(el) || 0) + 1);
    let arr = querySelectors.get(el);
    if (!arr) { arr = []; querySelectors.set(el, arr); }
    arr.push(sel);
  };
  const getQueryCount = (el) => queryCounts.get(el) || 0;
  const getQuerySelectors = (el) => querySelectors.get(el) || [];
  const resetQueryCounts = () => { queryCounts = new WeakMap(); querySelectors = new WeakMap(); };

  function makeClassList(el) {
    const set = new Set();
    const sync = () => { el._className = [...set].join(" "); };
    return {
      _setFromString(s) {
        set.clear();
        for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c);
        sync();
      },
      add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
      remove: (...cs) => { for (const c of cs) if (c) set.delete(c); sync(); },
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
      contains: (c) => set.has(c),
      [Symbol.iterator]: () => set.values(),
      toString: () => [...set].join(" "),
    };
  }

  function decodeAttr(s) {
    return String(s || "").replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
  }

  function matchesSimple(el, sel) {
    if (!el || !sel || el.nodeType !== 1) return false;
    const s = sel.trim();
    if (s.includes(",")) return s.split(",").some((part) => matchesSimple(el, part));
    if (s.includes(" ")) {
      const parts = s.split(/\s+/).filter(Boolean);
      if (!matchesSimple(el, parts[parts.length - 1])) return false;
      let cur = el.parentElement;
      for (let i = parts.length - 2; i >= 0; i--) {
        while (cur && !matchesSimple(cur, parts[i])) cur = cur.parentElement;
        if (!cur) return false;
        cur = cur.parentElement;
      }
      return true;
    }
    if (s.startsWith("#")) return el.id === s.slice(1);
    const attrM = [...s.matchAll(/\[([a-zA-Z0-9-]+)(?:="([^"]*)")?\]/g)];
    for (const am of attrM) {
      if (!el.hasAttribute(am[1])) return false;
      if (am[2] !== undefined && el.getAttribute(am[1]) !== am[2]) return false;
    }
    const noAttr = s.replace(/\[[^\]]*\]/g, "");
    const cls = [...noAttr.matchAll(/\.([a-zA-Z0-9_-]+)/g)].map((x) => x[1]);
    for (const c of cls) if (!el.classList.contains(c)) return false;
    const tagM = noAttr.match(/^([a-zA-Z][a-zA-Z0-9-]*)/);
    if (tagM && el.tagName !== tagM[1].toUpperCase()) return false;
    return !!(cls.length || attrM.length || tagM);
  }

  function collectDescendants(root, sel, out = []) {
    for (const ch of root.children) {
      if (matchesSimple(ch, sel)) out.push(ch);
      collectDescendants(ch, sel, out);
    }
    return out;
  }

  function setConnected(node, val) {
    node.isConnected = val;
    for (const ch of node.children || []) setConnected(ch, val);
  }

  function parseHtmlInto(parent, html) {
    parent.children = [];
    const src = String(html || "");
    const tagRe = /<\/?([a-zA-Z][a-zA-Z0-9-]*)([^>]*)>/g;
    const stack = [parent];
    const openPos = [0];
    let m;
    while ((m = tagRe.exec(src))) {
      const full = m[0];
      const tag = m[1].toUpperCase();
      const attrStr = m[2] || "";
      const isClose = full.startsWith("</");
      const isSelfClose = full.endsWith("/>") || /^(?:IMG|INPUT|BR|HR|PATH|CIRCLE|RECT|LINE)$/.test(tag);
      if (isClose) {
        if (stack.length > 1) {
          const closed = stack.pop();
          const startIdx = openPos.pop();
          closed._rawOuter = src.slice(startIdx, m.index + full.length);
          const gt = src.indexOf(">", startIdx);
          closed._rawInner = gt >= 0 ? src.slice(gt + 1, m.index) : "";
        }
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
      if (isSelfClose) {
        node._rawOuter = full;
        node._rawInner = "";
      } else {
        stack.push(node);
        openPos.push(m.index);
      }
    }
  }

  function makeEl(id = "", tagName = "DIV") {
    const attrs = new Map();
    const listeners = new Map();
    const el = {
      nodeType: 1,
      id,
      tagName: tagName.toUpperCase(),
      _className: "",
      _rawInner: "",
      _rawOuter: "",
      hidden: false,
      open: false,
      isConnected: false,
      dataset: {},
      children: [],
      parentElement: null,
      parentNode: null,
      scrollTop: 0,
      scrollHeight: 800,
      clientHeight: 600,
      scrollLeft: 0,
      scrollWidth: 400,
      clientWidth: 400,
      offsetWidth: 120,
      style: { setProperty: noop, removeProperty: noop, getPropertyValue: () => "" },
      get childNodes() { return this.children; },
      get childElementCount() { return this.children.length; },
      get firstElementChild() { return this.children[0] || null; },
      get lastElementChild() { return this.children[this.children.length - 1] || null; },
      get nextElementSibling() {
        if (!this.parentElement) return null;
        const idx = this.parentElement.children.indexOf(this);
        return idx >= 0 ? (this.parentElement.children[idx + 1] || null) : null;
      },
      get className() { return this._className; },
      set className(v) { this.classList._setFromString(v); },
      get innerHTML() {
        if (this.children.length && !this._rawInner) {
          return this.children.map((c) => c.outerHTML).join("");
        }
        return this._rawInner;
      },
      set innerHTML(v) {
        this._rawInner = String(v || "");
        const target = this.tagName === "TEMPLATE" ? this.content : this;
        parseHtmlInto(target, this._rawInner);
        for (const ch of target.children) setConnected(ch, this.isConnected);
      },
      get outerHTML() {
        if (this._rawOuter) return this._rawOuter;
        const t = this.tagName.toLowerCase();
        return "<" + t + (this._className ? ' class="' + this._className + '"' : "") + ">" + this.innerHTML + "</" + t + ">";
      },
      setAttribute(k, v) {
        const val = String(v);
        attrs.set(k, val);
        if (k === "id") this.id = val;
        if (k === "class") this.classList._setFromString(val);
        if (k.startsWith("data-")) {
          const camel = k.slice(5).replace(/-([a-z])/g, (_, ch) => ch.toUpperCase());
          this.dataset[camel] = val;
        }
      },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      hasAttribute(k) { return attrs.has(k); },
      removeAttribute(k) { attrs.delete(k); },
      appendChild(child) {
        if (child.parentElement) child.remove();
        child.parentElement = this;
        child.parentNode = this;
        setConnected(child, this.isConnected);
        this.children.push(child);
        return child;
      },
      insertBefore(child, ref) {
        if (child.parentElement) child.remove();
        child.parentElement = this;
        child.parentNode = this;
        setConnected(child, this.isConnected);
        const idx = ref ? this.children.indexOf(ref) : -1;
        if (idx >= 0) this.children.splice(idx, 0, child);
        else this.children.push(child);
        return child;
      },
      replaceWith(next) {
        const p = this.parentElement;
        if (!p) return;
        const idx = p.children.indexOf(this);
        if (idx >= 0) {
          if (next.parentElement) next.remove();
          next.parentElement = p;
          next.parentNode = p;
          setConnected(next, p.isConnected);
          p.children.splice(idx, 1, next);
          this.parentElement = null;
          this.parentNode = null;
          setConnected(this, false);
        }
      },
      remove() {
        const p = this.parentElement;
        if (!p) return;
        const idx = p.children.indexOf(this);
        if (idx >= 0) p.children.splice(idx, 1);
        this.parentElement = null;
        this.parentNode = null;
        setConnected(this, false);
      },
      insertAdjacentHTML(pos, html) {
        const tmp = makeEl("", "DIV");
        tmp.innerHTML = html;
        for (const ch of [...tmp.children]) {
          if (pos === "beforeend") this.appendChild(ch);
          else this.insertBefore(ch, this.firstElementChild);
        }
      },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") this.appendChild(n); },
      prepend(...ns) { for (let i = ns.length - 1; i >= 0; i--) if (ns[i] && typeof ns[i] === "object") this.insertBefore(ns[i], this.firstElementChild); },
      after: noop, focus: noop, blur: noop, click: noop, scrollIntoView: noop,
      showModal() { this.open = true; }, close() { this.open = false; },
      matches(sel) { return matchesSimple(this, sel); },
      contains(node) {
        if (node === this) return true;
        for (const ch of this.children) if (ch.contains(node)) return true;
        return false;
      },
      getBoundingClientRect() { return { top: 0, bottom: 56, left: 0, right: 480, width: 480, height: 56 }; },
      querySelector(sel) {
        incQuery(this, sel);
        return collectDescendants(this, sel)[0] || null;
      },
      querySelectorAll(sel) {
        incQuery(this, sel);
        return collectDescendants(this, sel);
      },
      closest(sel) {
        let cur = this;
        while (cur) {
          if (matchesSimple(cur, sel)) return cur;
          cur = cur.parentElement;
        }
        return null;
      },
      addEventListener(ev, fn) {
        if (!listeners.has(ev)) listeners.set(ev, []);
        listeners.get(ev).push(fn);
      },
      removeEventListener: noop,
      scrollTo: noop,
    };
    el.classList = makeClassList(el);
    if (el.tagName === "TEMPLATE") el.content = makeEl("tpl-content", "FRAGMENT");
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }

  const byId = new Map();
  const bySel = new Map();
  const reg = (id, tag = "DIV", cls = "") => {
    const el = makeEl(id, tag);
    if (cls) el.className = cls;
    el.isConnected = true;
    byId.set(id, el);
    bySel.set("#" + id, el);
    return el;
  };
  const wdBody = reg("wd-body", "DIV", "viewer chatbg wd-body");
  const wdThread = reg("wd-thread", "DIV", "thread");
  wdBody.appendChild(wdThread);
  reg("thread", "DIV", "thread");
  reg("super-thread", "DIV", "thread");
  reg("wd-live", "DIV");

  const getStubEl = (sel) => {
    if (bySel.has(sel)) return bySel.get(sel);
    const id = sel.startsWith("#") ? sel.slice(1) : "";
    const el = makeEl(id, "DIV");
    el.isConnected = true;
    el.parentElement = makeEl("", "DIV");
    bySel.set(sel, el);
    if (id) byId.set(id, el);
    return el;
  };
  for (const [fSel, iSel] of [
    ["#super-composer", "#super-input"],
    ["#composer", "#input"],
    ["#x-composer", "#x-input"],
    ["#td-composer", "#td-input"],
    ["#wd-composer", "#wd-input"],
  ]) {
    getStubEl(fSel).appendChild(getStubEl(iSel));
  }

  const documentObj = {
    hidden: false,
    body: makeEl("body", "BODY"),
    documentElement: makeEl("html", "HTML"),
    head: makeEl("head", "HEAD"),
    activeElement: null,
    hasFocus: () => true,
    createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
    querySelector: (sel) => {
      if (sel === "dialog[open]") return null;
      if (bySel.has(sel)) return bySel.get(sel);
      if (sel.startsWith("#")) return getStubEl(sel);
      return getStubEl(sel);
    },
    querySelectorAll: (sel) => collectDescendants(wdThread, sel),
    getElementById: (id) => byId.get(id) || getStubEl("#" + id),
    createElement: (tag) => makeEl("", tag),
    addEventListener: noop,
    removeEventListener: noop,
  };
  documentObj.activeElement = documentObj.body;
  documentObj.body.isConnected = true;
  documentObj.documentElement.isConnected = true;
  documentObj.head.isConnected = true;

  const sandbox = {
    console,
    setTimeout: () => 1, clearTimeout: noop,
    setInterval: () => 1, clearInterval: noop,
    queueMicrotask, URL, URLSearchParams,
    Math, Date, Map, Set, WeakMap, WeakSet, Promise, JSON, RegExp, Array, Object, Number, String, Boolean, Error,
    Blob, Uint8Array, TextEncoder, TextDecoder, atob, AbortController,
    crypto: { randomUUID: () => "stream-100ms-uuid" },
    performance: { now: () => Date.now() },
    navigator: { userAgent: "node", platform: "MacIntel", language: "zh-CN", clipboard: { writeText: async () => {} } },
    location: { hash: "#/calico", pathname: "/", search: "", origin: "http://localhost", href: "http://localhost/#/calico" },
    history: { state: null, replaceState: noop, pushState: noop, back: noop },
    localStorage: { getItem: () => null, setItem: noop, removeItem: noop },
    sessionStorage: { getItem: () => null, setItem: noop, removeItem: noop },
    matchMedia: () => ({ matches: false, addEventListener: noop }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    requestAnimationFrame: (fn) => { fn(); return 1; },
    cancelAnimationFrame: noop,
    addEventListener: noop,
    removeEventListener: noop,
    dispatchEvent: noop,
    fetch: async () => ({ ok: true, status: 200, json: async () => ({ ok: true }), text: async () => "" }),
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d?.detail; } },
    MutationObserver: class { observe() {} disconnect() {} },
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    HTMLDialogElement: { prototype: {} },
    EventSource: function() { return { addEventListener: noop, close: noop }; },
    document: documentObj,
    HTMLElement: function() {},
    isSecureContext: true,
    innerWidth: 1280,
    innerHeight: 800,
    CSS: { escape: (s) => String(s), supports: () => false },
    katex: { renderToString: (tex) => '<span class="katex">' + tex + "</span>" },
  };
  sandbox.window = sandbox;
  sandbox.globalThis = sandbox;
  sandbox.self = sandbox;

  vm.runInNewContext(i18nSrc, sandbox, { filename: "web/i18n.js" });
  const hook = "\n;globalThis.__TEST_EXPORTS__ = { drawThread, hydrateRichContent, hydrateRichNodes, patchAssistantContentInPlace, md, mermaidSvgCache };\n";
  const marker = "  boot();\n})();";
  assert.ok(appSrc.includes(marker), "web/app.js must end with boot()");
  const instrumented = appSrc.replace(marker, hook + "})();");
  vm.runInNewContext(instrumented, sandbox, { filename: "web/app.js" });

  return { T: sandbox.__TEST_EXPORTS__, wdThread, getQueryCount, getQuerySelectors, resetQueryCounts };
}

const { T, wdThread, getQueryCount, getQuerySelectors, resetQueryCounts } = createHarness();

// Turn 1: completed turn with rich content (table + code block + mermaid + link)
const turn1Reply = [
  "Turn 1 summary with https://example.com/docs",
  "",
  "| Key | Val |",
  "| --- | --- |",
  "| a   | 1   |",
  "",
  "~~~js",
  "const x = 1;",
  "~~~",
  "",
  "~~~mermaid",
  "graph TD",
  "A-->B",
  "~~~",
].join("\n").replace(/~~~/g, String.fromCharCode(96, 96, 96));

// Turn 2: streaming assistant reply that already finished a mermaid diagram and a code block,
// and is now streaming tokens into a trailing paragraph every 100ms.
const turn2Head = [
  "Intro paragraph.",
  "",
  "~~~mermaid",
  "graph LR",
  "X-->Y",
  "~~~",
  "",
  "~~~go",
  "fmt.Println(42)",
  "~~~",
  "",
  "| ColA | ColB |",
  "| ---- | ---- |",
  "| foo  | bar  |",
].join("\n").replace(/~~~/g, String.fromCharCode(96, 96, 96));

const makeMsgs = (tailText) => [
  { kind: "user", turn_id: "t1", started_at: 1000, text: "first question" },
  { kind: "assistant", turn_id: "t1", started_at: 1100, text: turn1Reply },
  { kind: "user", turn_id: "t2", started_at: 2000, text: "second question" },
  { kind: "assistant", turn_id: "t2", started_at: 2100, text: turn2Head + "\n\n" + tailText },
];

// Initial full render
T.drawThread(makeMsgs("Streaming chunk 1"), wdThread);
const turnNodes = wdThread.children.filter((c) => c.classList.contains("turn"));
assert.equal(turnNodes.length, 2, "expected 2 rendered turns");

const turn1Node = turnNodes[0];
const turn2Node = turnNodes[1];
const turn2Assistant = turn2Node.children.find((c) => c.classList.contains("assistant"));
assert.ok(turn2Assistant, "turn 2 must have .msg.assistant");
assert.equal(turn2Assistant.children.length, 5, "turn 2 assistant should have 5 block children (p, mermaid, code, table, p)");

const origMermaid = turn2Assistant.children[1];
const origCode = turn2Assistant.children[2];
const origTable = turn2Assistant.children[3];
// Simulate runtime hydration mutating the Mermaid card (is-ready + watched) before next streaming chunk.
origMermaid.classList.add("is-ready");
origMermaid.dataset.rvWatched = "1";

// Stream 3 incremental chunks into the trailing paragraph
resetQueryCounts();
T.drawThread(makeMsgs("Streaming chunk 1 + chunk 2"), wdThread);
T.drawThread(makeMsgs("Streaming chunk 1 + chunk 2 + chunk 3 with $E = mc^2$ and https://example.com/a"), wdThread);
T.drawThread(makeMsgs("Streaming chunk 1 + chunk 2 + chunk 3 with $E = mc^2$ and https://example.com/a\n\nNew trailing paragraph."), wdThread);

// 1. Root #wd-thread was NEVER scanned for full-container rich hydration, and old Turn 1 was NEVER queried.
const rootRichQueries = getQuerySelectors(wdThread).filter((sel) =>
  sel.includes("data-code-block") ||
  sel.includes("data-table-card") ||
  sel.includes("rv-card") ||
  sel.includes("md-math-pending") ||
  sel.includes("md-fold") ||
  sel.includes(".thumb") ||
  sel.includes("att-video-el")
);
assert.deepEqual(rootRichQueries, [], "root #wd-thread must not run full-container rich hydration queries on incremental streaming");
assert.equal(getQueryCount(turn1Node), 0, "Turn 1 must never be queried during Turn 2 streaming");

// 2. Completed leading blocks inside Turn 2's .msg.assistant kept exact DOM identity and were never re-queried.
assert.equal(turn2Assistant.children[1], origMermaid, "completed Mermaid card DOM node must stay intact");
assert.equal(turn2Assistant.children[2], origCode, "completed code block DOM node must stay intact");
assert.equal(turn2Assistant.children[3], origTable, "completed table card DOM node must stay intact");
assert.equal(getQueryCount(origMermaid), 0, "completed Mermaid card must not be re-hydrated on trailing text chunks");
assert.equal(getQueryCount(origCode), 0, "completed code block must not be re-hydrated on trailing text chunks");
assert.equal(getQueryCount(origTable), 0, "completed table card must not be re-hydrated on trailing text chunks");

// 3. New trailing block(s) arrived with rendered KaTeX + link intact!
const pWithMathAndLink = turn2Assistant.children[4];
assert.ok(pWithMathAndLink.outerHTML.includes("katex"), "KaTeX must render cleanly in streaming paragraph");
assert.ok(pWithMathAndLink.outerHTML.includes("https://example.com/a"), "URL link must render cleanly in streaming paragraph");
assert.equal(turn2Assistant.children.length, 6, "appended trailing paragraph must be present");

// 4. When a brand new table card streams in as a trailing direct block child of .msg.assistant,
// hydrateRichNodes hydrates THAT block directly (self-matching [data-table-card]).
const newTableMd = "\n\n| N | V |\n| --- | --- |\n| 1 | 2 |";
T.drawThread(makeMsgs("Streaming chunk 1 + chunk 2 + chunk 3 with $E = mc^2$ and https://example.com/a\n\nNew trailing paragraph." + newTableMd), wdThread);
const newTableBlock = turn2Assistant.children[turn2Assistant.children.length - 1];
assert.ok(newTableBlock.hasAttribute("data-table-card"), "trailing block should be the newly streamed table card");
assert.equal(newTableBlock._richHydrated, true, "newly streamed direct-child table card must be hydrated via self-match");
assert.equal(turn2Assistant.children[1], origMermaid, "earlier Mermaid card remains untouched when new table appends");

// 5. When a brand new long foldable code block streams in at the tail,
// hydrateRichNodes hydrates THAT direct-child [data-code-block] via self-match too.
const longCodeLines = Array.from({ length: 24 }, (_, idx) => "const v" + idx + " = " + idx + ";").join("\n");
const newCodeMd = "\n\n" + String.fromCharCode(96, 96, 96) + "js\n" + longCodeLines + "\n" + String.fromCharCode(96, 96, 96);
T.drawThread(makeMsgs("Streaming chunk 1 + chunk 2 + chunk 3 with $E = mc^2$ and https://example.com/a\n\nNew trailing paragraph." + newTableMd + newCodeMd), wdThread);
const newCodeBlock = turn2Assistant.children[turn2Assistant.children.length - 1];
assert.ok(newCodeBlock.hasAttribute("data-code-block"), "trailing block should be the newly streamed code block");
assert.equal(newCodeBlock._richHydrated, true, "newly streamed direct-child foldable code block must be hydrated via self-match");
assert.equal(turn2Assistant.children[1], origMermaid, "earlier Mermaid card still intact");
assert.equal(turn2Assistant.children[turn2Assistant.children.length - 2], newTableBlock, "previous table card stayed intact when code block appended");
`
	out, err := runNodeTestWithTimeout(t, 15*time.Second, "", jsTest, root)
	if err != nil {
		t.Fatalf("JS incremental hydration test failed: %v\n%s", err, string(out))
	}
}
