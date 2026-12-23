package calico

import (
	"bufio"
	"bytes"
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
	"unicode/utf8"
)

func TestCleanTopic(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in, want string
	}{
		{"", ""},
		{"   \t\r\n  ", ""},
		{"\x00\x07\x1f", ""},
		{"插件误报排查", "插件误报排查"},
		{"  插件误报\n\t排查  ", "插件误报 排查"},
		{"Fix\x00  Auth\r\nRefresh\t", "Fix Auth Refresh"},
		{strings.Repeat("测", 80), strings.Repeat("测", topicMaxRunes)},
		{strings.Repeat("a", 63) + "  tail", strings.Repeat("a", 63)},
	}
	for _, tc := range cases {
		got := cleanTopic(tc.in)
		if got != tc.want {
			t.Errorf("cleanTopic(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if !utf8.ValidString(got) {
			t.Errorf("cleanTopic(%q) produced invalid UTF-8", tc.in)
		}
		if utf8.RuneCountInString(got) > topicMaxRunes {
			t.Errorf("cleanTopic(%q) rune count = %d, want <= %d", tc.in, utf8.RuneCountInString(got), topicMaxRunes)
		}
	}
}

func TestParseReplyAndSpawnTopicFlags(t *testing.T) {
	t.Parallel()

	// 1) calico reply --topic (both before and after positional text).
	rb1, err := parseReply([]string{"--re", "t12", "--topic", "  插件误报\n排查  ", "已定位到配置冲突"}, nil, true)
	if err != nil {
		t.Fatalf("parseReply with --topic: %v", err)
	}
	if rb1["topic"] != "插件误报 排查" || rb1["re"] != "t12" || rb1["text"] != "已定位到配置冲突" {
		t.Fatalf("unexpected parseReply body: %+v", rb1)
	}

	rb2, err := parseReply([]string{"顺手补了日志", "--topic", "构建依赖冲突"}, nil, true)
	if err != nil {
		t.Fatalf("parseReply trailing --topic: %v", err)
	}
	if rb2["topic"] != "构建依赖冲突" || rb2["text"] != "顺手补了日志" {
		t.Fatalf("unexpected trailing parseReply body: %+v", rb2)
	}

	rbBlank, err := parseReply([]string{"--topic", "  \t\n ", "普通回复"}, nil, true)
	if err != nil {
		t.Fatalf("parseReply blank --topic: %v", err)
	}
	if _, exists := rbBlank["topic"]; exists {
		t.Fatalf("blank --topic should be omitted from reply body, got %+v", rbBlank)
	}

	// 2) calico spawn --topic (fresh, trailing, resume, and blank).
	sb1, err := parseSpawn([]string{"--name", "fix-plugin", "--label", "查插件误报", "--topic", "  插件误报\t排查 ", "排查插件告警"}, nil, true)
	if err != nil {
		t.Fatalf("parseSpawn with --topic: %v", err)
	}
	if sb1["topic"] != "插件误报 排查" || sb1["name"] != "fix-plugin" || sb1["task"] != "排查插件告警" {
		t.Fatalf("unexpected parseSpawn body: %+v", sb1)
	}

	sb2, err := parseSpawn([]string{"修复构建冲突", "--topic", "构建依赖冲突", "--resume", "fix-plugin"}, nil, true)
	if err != nil {
		t.Fatalf("parseSpawn trailing --topic + --resume: %v", err)
	}
	if sb2["topic"] != "构建依赖冲突" || sb2["resume"] != "fix-plugin" || sb2["task"] != "修复构建冲突" {
		t.Fatalf("unexpected trailing parseSpawn body: %+v", sb2)
	}

	sbBlank, err := parseSpawn([]string{"--topic", "   ", "普通任务"}, nil, true)
	if err != nil {
		t.Fatalf("parseSpawn blank --topic: %v", err)
	}
	if _, exists := sbBlank["topic"]; exists {
		t.Fatalf("blank --topic should be omitted from spawn body, got %+v", sbBlank)
	}
}

func TestReplyTopicPersistenceBackbindAndMessagesMD(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "herd.db")
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{token: "test-tok", home: dir, web: fstest.MapFS{}}
	sp := &Super{s: srv, db: db, dir: dir, bin: "calico", st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp
	mux := http.NewServeMux()
	srv.superRoutes(mux)

	postJSON := func(path string, body map[string]any) (int, map[string]any) {
		b, _ := json.Marshal(body)
		req := httptest.NewRequest("POST", path, bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer test-tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// A) User sends vague message -> Reply with --re and --topic auto-backbinds source entry (copy-on-write).
	code, s1 := postJSON("/api/super/say", map[string]any{"text": "处理下"})
	if code != 200 {
		t.Fatalf("say 1 status=%d body=%+v", code, s1)
	}
	e1ID := s1["entry"].(string)
	sp.mu.Lock()
	snapBefore := sp.findEntryLocked(e1ID)
	sp.mu.Unlock()

	code, r1 := postJSON("/api/super/reply", map[string]any{
		"re":    e1ID,
		"topic": "  插件误报\n排查  ",
		"text":  "定位到是规则误命中，正在处理。",
	})
	if code != 200 {
		t.Fatalf("reply 1 status=%d body=%+v", code, r1)
	}
	if r1["topic"] != "插件误报 排查" {
		t.Fatalf("reply 1 response topic = %v, want 插件误报 排查", r1["topic"])
	}
	r1ID := r1["entry"].(string)
	sp.mu.Lock()
	e1After := sp.findEntryLocked(e1ID)
	r1Entry := sp.findEntryLocked(r1ID)
	sp.mu.Unlock()
	if snapBefore.Topic != "" {
		t.Fatalf("copy-on-write violated: pre-reply snapshot mutated to %q", snapBefore.Topic)
	}
	if e1After == nil || e1After.Topic != "插件误报 排查" {
		t.Fatalf("source entry e1 not backbound: %+v", e1After)
	}
	if r1Entry == nil || r1Entry.Topic != "插件误报 排查" {
		t.Fatalf("reply entry r1 topic missing: %+v", r1Entry)
	}

	// B) Reply with --re to an ALREADY-tagged entry must NOT overwrite the source's topic
	//    and locks the reply to the source's existing topic with a warning instead of drifting.
	code, r1b := postJSON("/api/super/reply", map[string]any{
		"re":    e1ID,
		"topic": "另一个新话题",
		"text":  "顺带另起一题。",
	})
	if code != 200 {
		t.Fatalf("reply 1b status=%d", code)
	}
	if r1b["topic"] != "插件误报 排查" {
		t.Fatalf("reply 1b response topic = %v, want locked 插件误报 排查", r1b["topic"])
	}
	if warn, _ := r1b["warning"].(string); !strings.Contains(warn, "already belongs to topic") {
		t.Fatalf("reply 1b warning = %q, want cross-topic lock warning", warn)
	}
	sp.mu.Lock()
	e1Kept := sp.findEntryLocked(e1ID)
	r1bEntry := sp.findEntryLocked(r1b["entry"].(string))
	sp.mu.Unlock()
	if e1Kept.Topic != "插件误报 排查" {
		t.Fatalf("existing source topic overwritten: got %q, want 插件误报 排查", e1Kept.Topic)
	}
	if r1bEntry.Topic != "插件误报 排查" {
		t.Fatalf("new reply topic = %q, want locked 插件误报 排查", r1bEntry.Topic)
	}

	// C) Reply WITHOUT --re during an unambiguous single-trigger router turn backbinds that trigger's user entry.
	code, s2 := postJSON("/api/super/say", map[string]any{"text": "看看这个截图"})
	if code != 200 {
		t.Fatalf("say 2 status=%d", code)
	}
	e2ID := s2["entry"].(string)
	t2ID := s2["trigger"].(string)
	sp.mu.Lock()
	sp.routerTurnTriggers = []string{t2ID}
	sp.mu.Unlock()

	code, r2 := postJSON("/api/super/reply", map[string]any{
		"topic": "构建依赖冲突",
		"text":  "已查明是锁文件版本不一致。",
	})
	if code != 200 {
		t.Fatalf("reply 2 status=%d", code)
	}
	sp.mu.Lock()
	e2After := sp.findEntryLocked(e2ID)
	r2Entry := sp.findEntryLocked(r2["entry"].(string))
	sp.mu.Unlock()
	if e2After == nil || e2After.Topic != "构建依赖冲突" {
		t.Fatalf("unquoted active-turn source e2 not backbound: %+v", e2After)
	}
	if r2Entry == nil || r2Entry.Topic != "构建依赖冲突" {
		t.Fatalf("reply r2 topic = %+v", r2Entry)
	}

	// D) Ambiguous multi-trigger batch without --re refuses to guess which user entry to backbind.
	code, s3a := postJSON("/api/super/say", map[string]any{"text": "问题甲"})
	if code != 200 {
		t.Fatalf("say 3a status=%d", code)
	}
	code, s3b := postJSON("/api/super/say", map[string]any{"text": "问题乙"})
	if code != 200 {
		t.Fatalf("say 3b status=%d", code)
	}
	e3aID, t3aID := s3a["entry"].(string), s3a["trigger"].(string)
	e3bID, t3bID := s3b["entry"].(string), s3b["trigger"].(string)
	sp.mu.Lock()
	sp.routerTurnTriggers = []string{t3aID, t3bID}
	sp.mu.Unlock()

	code, r3 := postJSON("/api/super/reply", map[string]any{
		"topic": "多源隔离话题",
		"text":  "单独回复，不猜源消息。",
	})
	if code != 200 {
		t.Fatalf("reply 3 status=%d", code)
	}
	sp.mu.Lock()
	e3aAfter := sp.findEntryLocked(e3aID)
	e3bAfter := sp.findEntryLocked(e3bID)
	r3Entry := sp.findEntryLocked(r3["entry"].(string))
	sp.mu.Unlock()
	if e3aAfter.Topic != "" || e3bAfter.Topic != "" {
		t.Fatalf("ambiguous batch must not backbind either entry: a=%q b=%q", e3aAfter.Topic, e3bAfter.Topic)
	}
	if r3Entry.Topic != "多源隔离话题" {
		t.Fatalf("r3 topic = %q, want 多源隔离话题", r3Entry.Topic)
	}

	// E) Plain reply without --topic leaves Topic empty and omits topic in JSON.
	code, rPlain := postJSON("/api/super/reply", map[string]any{"text": "普通无话题回复"})
	if code != 200 {
		t.Fatalf("plain reply status=%d", code)
	}
	if _, hasTopic := rPlain["topic"]; hasTopic {
		t.Fatalf("plain reply response should omit topic, got %+v", rPlain)
	}
	sp.mu.Lock()
	rPlainEntry := sp.findEntryLocked(rPlain["entry"].(string))
	sp.mu.Unlock()
	if rPlainEntry.Topic != "" {
		t.Fatalf("plain reply topic = %q, want empty", rPlainEntry.Topic)
	}
	rawPlain, _ := json.Marshal(rPlainEntry)
	if strings.Contains(string(rawPlain), `"topic"`) {
		t.Fatalf("empty Entry.Topic must be omitted from JSON: %s", rawPlain)
	}

	// F) memory/messages.md includes [topic: xxx] for tagged replies and keeps exact original format for untagged replies.
	sp.ensureMemory()
	msgBytes, err := os.ReadFile(filepath.Join(sp.memDir(), "messages.md"))
	if err != nil {
		t.Fatalf("read messages.md: %v", err)
	}
	msgMD := string(msgBytes)
	if !strings.Contains(msgMD, "[chat:main] [topic: 插件误报 排查] 定位到是规则误命中，正在处理。") {
		t.Fatalf("messages.md missing [topic: ...] tag:\n%s", msgMD)
	}
	if !strings.Contains(msgMD, "[chat:main] 普通无话题回复") || strings.Contains(msgMD, "[topic:] 普通无话题回复") {
		t.Fatalf("messages.md altered format for untagged reply:\n%s", msgMD)
	}

	// G) ROUTER.md documents optional --topic concisely.
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}
	routerBytes, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatalf("read ROUTER.md: %v", err)
	}
	routerStr := string(routerBytes)
	for _, want := range []string{`[--topic "t"]`, "`--topic`", "`messages.md`"} {
		if !strings.Contains(routerStr, want) {
			t.Fatalf("ROUTER.md missing %q:\n%s", want, routerStr)
		}
	}

	// H) SQLite round-trip persistence + backbind of a trimmed older entry stored only in SQLite.
	sp.flush()
	reloaded, err := loadState(db, dir)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	foundE1, foundR1 := false, false
	for _, e := range reloaded.Entries {
		if e.ID == e1ID && e.Topic == "插件误报 排查" {
			foundE1 = true
		}
		if e.ID == r1ID && e.Topic == "插件误报 排查" {
			foundR1 = true
		}
	}
	if !foundE1 || !foundR1 {
		t.Fatalf("reloaded SQLite state missing persisted topics: foundE1=%v foundR1=%v", foundE1, foundR1)
	}

	// Push e3a out of in-memory window into SQLite, then backbind via --re e3a --topic.
	sp.mu.Lock()
	for i := 0; i < 620; i++ {
		sp.addEntryLocked("calico", mainThread, fmt.Sprintf("pad %d", i), "", "")
	}
	sp.mu.Unlock()
	sp.flush()

	code, rOld := postJSON("/api/super/reply", map[string]any{
		"re":    e3aID,
		"topic": "跨窗口回绑",
		"text":  "回溯到更早的消息。",
	})
	if code != 200 || rOld["topic"] != "跨窗口回绑" {
		t.Fatalf("old backbind reply status=%d body=%+v", code, rOld)
	}
	var rawOld string
	if err := db.QueryRow(`SELECT data FROM entries WHERE id = ?`, e3aID).Scan(&rawOld); err != nil {
		t.Fatalf("query trimmed entry %s: %v", e3aID, err)
	}
	var oldEnt Entry
	if err := json.Unmarshal([]byte(rawOld), &oldEnt); err != nil {
		t.Fatalf("unmarshal trimmed entry: %v", err)
	}
	if oldEnt.Topic != "跨窗口回绑" {
		t.Fatalf("trimmed SQLite entry topic = %q, want 跨窗口回绑", oldEnt.Topic)
	}
}

func TestSpawnTopicPersistenceBackbindAndResume(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	workDir := filepath.Join(dir, "repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	localBin := filepath.Join(dir, ".local", "bin")
	if err := os.MkdirAll(localBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localBin, "claude"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Settings.WorkerKind = "claude"
	st.Settings.WorkerCwd = workDir

	var mu sync.Mutex
	var wsSeq int
	mockDial := func(ctx context.Context) (net.Conn, error) {
		c1, c2 := net.Pipe()
		go func() {
			defer c2.Close()
			rd := bufio.NewReader(c2)
			line, err := rd.ReadBytes('\n')
			if err != nil {
				return
			}
			var req struct {
				ID     string         `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			if json.Unmarshal(line, &req) != nil {
				return
			}
			var res any
			mu.Lock()
			switch req.Method {
			case "workspace.create":
				wsSeq++
				res = map[string]any{
					"workspace": map[string]any{"workspace_id": fmt.Sprintf("w%d", wsSeq)},
					"root_pane": map[string]any{"pane_id": fmt.Sprintf("w%d:p1", wsSeq)},
				}
			case "workspace.list":
				res = map[string]any{"workspaces": []any{}}
			case "pane.list":
				res = map[string]any{"panes": []any{}}
			case "agent.list":
				res = map[string]any{"agents": []any{}}
			default:
				res = map[string]any{"ok": true}
			}
			mu.Unlock()
			resp, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
			_, _ = c2.Write(append(resp, '\n'))
		}()
		return c1, nil
	}

	herdr := newHerdr(filepath.Join(dir, "mock-herdr.sock"), "devbox", dir)
	herdr.local.conn.dial = mockDial
	srv := &Server{herdr: herdr, token: "test-tok", home: dir, web: fstest.MapFS{}, auths: newAuth(db, "test-tok")}
	sp := &Super{s: srv, db: db, dir: dir, bin: "calico", st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp
	mux := http.NewServeMux()
	srv.superRoutes(mux)

	postJSON := func(path string, body map[string]any) (int, map[string]any) {
		b, _ := json.Marshal(body)
		req := httptest.NewRequest("POST", path, bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer test-tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// 1) Spawn with --topic and --origin -> persists Worker.Topic and auto-backbinds untagged OriginEntry.
	code, sayOut := postJSON("/api/super/say", map[string]any{"text": "处理下这个报错"})
	if code != 200 {
		t.Fatalf("say status=%d", code)
	}
	origID := sayOut["entry"].(string)

	code, sp1 := postJSON("/api/super/spawn", map[string]any{
		"name":   "wk-topic-a",
		"label":  "查插件误报",
		"origin": origID,
		"topic":  "  插件误报\n排查  ",
		"task":   "排查并修复插件误报",
	})
	if code != 202 {
		t.Fatalf("spawn 1 status=%d body=%+v", code, sp1)
	}
	if sp1["topic"] != "插件误报 排查" || sp1["origin_entry"] != origID {
		t.Fatalf("spawn 1 response unexpected: %+v", sp1)
	}
	sp.mu.Lock()
	w1 := sp.st.Workers["wk-topic-a"]
	origAfter := sp.findEntryLocked(origID)
	sp.mu.Unlock()
	if w1 == nil || w1.Topic != "插件误报 排查" {
		t.Fatalf("worker topic = %+v, want 插件误报 排查", w1)
	}
	if origAfter == nil || origAfter.Topic != "插件误报 排查" {
		t.Fatalf("origin entry not backbound by spawn: %+v", origAfter)
	}
	showText, ok := sp.Show("wk-topic-a")
	if !ok || !strings.Contains(showText, "topic: 插件误报 排查") {
		t.Fatalf("Show(wk-topic-a) missing topic line:\n%s", showText)
	}

	// SQLite round-trip preserves Worker.Topic.
	sp.flush()
	reloaded, err := loadState(db, dir)
	if err != nil {
		t.Fatalf("loadState: %v", err)
	}
	if rw := reloaded.Workers["wk-topic-a"]; rw == nil || rw.Topic != "插件误报 排查" {
		t.Fatalf("reloaded worker topic = %+v", rw)
	}

	// 2) Mark wk-topic-a stopped with a resumable session -> spawn --resume WITHOUT --topic preserves old Worker.Topic.
	sp.mu.Lock()
	sp.st.Workers["wk-topic-a"].Ended = true
	sp.st.Workers["wk-topic-a"].Status = "gone"
	sp.st.Workers["wk-topic-a"].Session = "sess-topic-1"
	sp.mu.Unlock()

	code, spResume := postJSON("/api/super/spawn", map[string]any{
		"resume": "wk-topic-a",
		"task":   "继续补充回归单测",
	})
	if code != 202 {
		t.Fatalf("spawn resume status=%d body=%+v", code, spResume)
	}
	if spResume["topic"] != "插件误报 排查" {
		t.Fatalf("resumed worker topic = %v, want preserved 插件误报 排查", spResume["topic"])
	}

	// 3) spawn --resume WITH explicit --topic overrides the previous topic cleanly.
	sp.mu.Lock()
	sp.st.Workers["wk-topic-a"].Ended = true
	sp.st.Workers["wk-topic-a"].Status = "gone"
	sp.st.Workers["wk-topic-a"].Session = "sess-topic-2"
	sp.mu.Unlock()

	code, spOverride := postJSON("/api/super/spawn", map[string]any{
		"resume": "wk-topic-a",
		"topic":  "插件误报回归验收",
		"task":   "跑实机验收",
	})
	if code != 202 {
		t.Fatalf("spawn resume override status=%d body=%+v", code, spOverride)
	}
	if spOverride["topic"] != "插件误报回归验收" {
		t.Fatalf("overridden resume topic = %v, want 插件误报回归验收", spOverride["topic"])
	}

	// 4) Fresh spawn omitting --topic inherits Topic from an already-tagged OriginEntry.
	code, spInherit := postJSON("/api/super/spawn", map[string]any{
		"name":   "wk-topic-b",
		"origin": origID,
		"task":   "顺手核对文档",
	})
	if code != 202 {
		t.Fatalf("spawn inherit status=%d body=%+v", code, spInherit)
	}
	if spInherit["topic"] != "插件误报 排查" {
		t.Fatalf("fresh spawn did not inherit origin entry topic: %+v", spInherit)
	}
}

func TestRouterTopicWebUIContractsJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const topicFixture = require(process.env.CALICO_TOPIC_TEST_HELPER);
const assert = require("assert/strict");

const rootDir = process.argv[1];
const webBundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
const webThreadSrc = webBundle.readWebAppThreadJS(rootDir);

// Minimal real-child-tree DomNode so patchThreadDrawerList exercises its real keyed DOM patcher (not innerHTML fallback).
const VOID_TAGS = new Set(["IMG", "INPUT", "BR", "HR", "META", "LINK", "PATH", "CIRCLE", "RECT", "ELLIPSE"]);
function unescAttr(s) {
  return String(s || "").replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
}
function camelToDataAttr(prop) {
  return "data-" + String(prop).replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
}
class TextNode {
  constructor(text) {
    this.nodeType = 3;
    this.textContent = String(text ?? "");
    Object.defineProperty(this, "parentNode", { value: null, writable: true, configurable: true, enumerable: false });
  }
  get outerHTML() { return this.textContent; }
  [Symbol.for("nodejs.util.inspect.custom")]() { return "<TextNode " + JSON.stringify(this.textContent.slice(0, 40)) + ">"; }
}
class DomNode {
  constructor(tag = "DIV", id = "") {
    this.nodeType = tag === "#fragment" ? 11 : 1;
    this.tagName = String(tag).toUpperCase();
    this.childNodes = [];
    Object.defineProperties(this, {
      parentNode: { value: null, writable: true, configurable: true, enumerable: false },
      _calicoNodes: { value: null, writable: true, configurable: true, enumerable: false },
      _tdNodes: { value: null, writable: true, configurable: true, enumerable: false },
    });
    this[Symbol.for("nodejs.util.inspect.custom")] = () => "<DomNode " + (this.tagName || "") + "#" + (this.id || "") + "." + (this.className || "") + ">";
    this._attrs = new Map();
    this._listeners = new Map();
    this._classes = new Set();
    this._qs = {};
    this._qsa = {};
    this._innerHTML = "";
    this.hidden = false;
    this.disabled = false;
    this.checked = false;
    this.value = "";
    this.scrollTop = 0;
    this.scrollHeight = 300;
    this.clientWidth = 1100;
    this.clientHeight = 760;
    this.offsetWidth = 300;
    this.offsetHeight = 600;
    this.offsetParent = {};
    this.isConnected = true;
    this._styleProps = new Map();
    const self = this;
    this.style = {
      height: "", opacity: "", transform: "", top: "", overflow: "", width: "",
      setProperty(k, v) { self._styleProps.set(k, String(v)); },
      getPropertyValue(k) { return self._styleProps.get(k) || ""; },
      removeProperty(k) { self._styleProps.delete(k); },
    };
    this.classList = {
      add: (...cs) => { for (const c of cs) if (c) self._classes.add(c); self._syncClass(); },
      remove: (...cs) => { for (const c of cs) self._classes.delete(c); self._syncClass(); },
      toggle: (c, f) => { const on = f === undefined ? !self._classes.has(c) : !!f; if (on) self._classes.add(c); else self._classes.delete(c); self._syncClass(); return on; },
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
  _syncClass() { const s = [...this._classes].join(" "); if (s) this._attrs.set("class", s); else this._attrs.delete("class"); }
  get id() { return this._attrs.get("id") || ""; }
  set id(v) { if (v) this._attrs.set("id", String(v)); else this._attrs.delete("id"); }
  get className() { return this._attrs.get("class") || ""; }
  set className(v) { this._classes = new Set(String(v || "").trim().split(/\s+/).filter(Boolean)); this._syncClass(); }
  get title() { return this._attrs.get("title") || ""; }
  set title(v) { this._attrs.set("title", String(v)); }
  get parentElement() { return this.parentNode && this.parentNode.nodeType === 1 ? this.parentNode : null; }
  get children() { return this.childNodes.filter((n) => n.nodeType === 1); }
  get childElementCount() { return this.children.length; }
  get firstChild() { return this.childNodes[0] || null; }
  get firstElementChild() { return this.children[0] || null; }
  get lastElementChild() { const cs = this.children; return cs[cs.length - 1] || null; }
  get nextElementSibling() {
    if (!this.parentNode) return null;
    const cs = this.parentNode.childNodes;
    const i = cs.indexOf(this);
    for (let j = i + 1; j < cs.length; j++) if (cs[j].nodeType === 1) return cs[j];
    return null;
  }
  setAttribute(k, v) {
    const val = String(v);
    this._attrs.set(k, val);
    if (k === "class") this._classes = new Set(val.trim().split(/\s+/).filter(Boolean));
  }
  getAttribute(k) { return this._attrs.has(k) ? this._attrs.get(k) : null; }
  removeAttribute(k) { this._attrs.delete(k); if (k === "class") this._classes.clear(); }
  hasAttribute(k) { return this._attrs.has(k); }
  appendChild(node) {
    if (node.nodeType === 11) {
      for (const ch of [...node.childNodes]) this.appendChild(ch);
      return node;
    }
    if (node.parentNode) node.parentNode.removeChild(node);
    node.parentNode = this;
    this.childNodes.push(node);
    return node;
  }
  insertBefore(node, ref) {
    if (!ref) return this.appendChild(node);
    if (node.nodeType === 11) {
      for (const ch of [...node.childNodes]) this.insertBefore(ch, ref);
      return node;
    }
    if (node.parentNode) node.parentNode.removeChild(node);
    const idx = this.childNodes.indexOf(ref);
    node.parentNode = this;
    if (idx < 0) this.childNodes.push(node);
    else this.childNodes.splice(idx, 0, node);
    return node;
  }
  removeChild(node) {
    const idx = this.childNodes.indexOf(node);
    if (idx >= 0) { this.childNodes.splice(idx, 1); node.parentNode = null; }
    return node;
  }
  replaceChild(next, old) {
    const idx = this.childNodes.indexOf(old);
    if (idx < 0) return old;
    if (next.parentNode) next.parentNode.removeChild(next);
    next.parentNode = this;
    old.parentNode = null;
    this.childNodes[idx] = next;
    return old;
  }
  append(...nodes) { for (const n of nodes) this.appendChild(typeof n === "string" ? new TextNode(n) : n); }
  remove() { if (this.parentNode) this.parentNode.removeChild(this); }
  contains(node) { let c = node; while (c) { if (c === this) return true; c = c.parentNode; } return false; }
  matches(sel) {
    if (!sel) return false;
    for (const rawPart of sel.split(",")) {
      let s = rawPart.trim().replace(/^:scope\s*>\s*/, "");
      if (!s) continue;
      let ok = true;
      const attrs = [...s.matchAll(/\[([^\]=]+)(?:="([^"]*)")?\]/g)];
      s = s.replace(/\[[^\]]+\]/g, "");
      const classes = [...s.matchAll(/\.([A-Za-z0-9_-]+)/g)].map((m) => m[1]);
      s = s.replace(/\.[A-Za-z0-9_-]+/g, "");
      const idM = s.match(/#([A-Za-z0-9_-]+)/);
      if (idM) { if (this.id !== idM[1]) ok = false; s = s.replace(/#[A-Za-z0-9_-]+/g, ""); }
      const tag = s.trim().toUpperCase();
      if (tag && tag !== "*" && this.tagName !== tag) ok = false;
      for (const c of classes) if (!this._classes.has(c)) ok = false;
      for (const [, k, v] of attrs) {
        if (!this._attrs.has(k)) { ok = false; break; }
        if (v !== undefined && this._attrs.get(k) !== v) { ok = false; break; }
      }
      if (ok) return true;
    }
    return false;
  }
  querySelectorAll(sel) {
    if (this._qsa[sel]) return this._qsa[sel];
    const out = [];
    const walk = (node) => {
      for (const ch of node.childNodes) {
        if (ch.nodeType === 1) {
          if (ch.matches(sel)) out.push(ch);
          walk(ch);
        }
      }
    };
    walk(this);
    return out;
  }
  querySelector(sel) {
    if (this._qs[sel]) return this._qs[sel];
    return this.querySelectorAll(sel)[0] || null;
  }
  closest(sel) { let c = this; while (c && c.nodeType === 1) { if (c.matches(sel)) return c; c = c.parentNode; } return null; }
  addEventListener(type, fn) { if (!this._listeners.has(type)) this._listeners.set(type, []); this._listeners.get(type).push(fn); }
  removeEventListener(type, fn) { const l = this._listeners.get(type); if (l) { const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); } }
  dispatch(type, ev = {}) {
    const e = { type, target: this, currentTarget: this, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, stopPropagation() {}, composedPath: () => [this], ...ev };
    for (const fn of [...(this._listeners.get(type) || [])]) fn(e);
    return e;
  }
  focus() {}
  blur() {}
  click() {}
  scrollIntoView() {}
  getBoundingClientRect() { return { top: 0, bottom: 40, left: 0, right: 300, width: 300, height: 40 }; }
  get textContent() { return this.childNodes.map((n) => n.textContent).join(""); }
  set textContent(v) { this.childNodes = []; if (v !== "" && v !== null && v !== undefined) this.appendChild(new TextNode(v)); }
  get innerHTML() {
    if (this.tagName === "TEMPLATE") return this.content.childNodes.map((n) => n.outerHTML).join("");
    return this.childNodes.length ? this.childNodes.map((n) => n.outerHTML).join("") : this._innerHTML;
  }
  set innerHTML(html) {
    const target = this.tagName === "TEMPLATE" ? this.content : this;
    target.childNodes = [];
    this._innerHTML = String(html || "");
    parseHtmlInto(target, this._innerHTML);
  }
  get outerHTML() {
    const t = this.tagName.toLowerCase();
    let a = "";
    for (const [k, v] of this._attrs.entries()) a += " " + k + '="' + String(v).replace(/"/g, "&quot;") + '"';
    if (VOID_TAGS.has(this.tagName)) return "<" + t + a + ">";
    return "<" + t + a + ">" + this.childNodes.map((n) => n.outerHTML).join("") + "</" + t + ">";
  }
}
function parseHtmlInto(root, html) {
  const stack = [root];
  const re = /<!--[\s\S]*?-->|<\/([A-Za-z][A-Za-z0-9-]*)>|<([A-Za-z][A-Za-z0-9-]*)((?:\s+[^<>]*?)?)\s*(\/?)>|([^<]+)/g;
  let m;
  while ((m = re.exec(html)) !== null) {
    const cur = stack[stack.length - 1];
    if (m[5] !== undefined) { cur.appendChild(new TextNode(m[5])); continue; }
    if (m[1]) {
      const closeTag = m[1].toUpperCase();
      for (let i = stack.length - 1; i > 0; i--) {
        if (stack[i].tagName === closeTag) { stack.length = i; break; }
      }
      continue;
    }
    if (m[2]) {
      const el = new DomNode(m[2]);
      const attrStr = m[3] || "";
      const aRe = /([A-Za-z_:][A-Za-z0-9_.:-]*)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+)))?/g;
      let am;
      while ((am = aRe.exec(attrStr)) !== null) {
        const val = am[2] ?? am[3] ?? am[4] ?? "";
        el.setAttribute(am[1], unescAttr(val));
      }
      cur.appendChild(el);
      if (!m[4] && !VOID_TAGS.has(el.tagName)) stack.push(el);
    }
  }
}

function runSuite(label, appSrc) {
  const bySel = new Map();
  function getEl(sel) {
    if (!bySel.has(sel)) {
      const tag = sel === "#super-input" || sel === "#td-input" ? "TEXTAREA" : "DIV";
      const el = new DomNode(tag, sel.startsWith("#") ? sel.slice(1) : "");
      const parent = new DomNode("DIV");
      parent.appendChild(el);
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  }
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
    const f = getEl(formSel);
    f._qs["textarea"] = getEl(inputSel);
    f._qs[".send"] = formSel === "#td-composer" ? getEl("#td-send") : new DomNode("BUTTON");
    f._qs[".files"] = new DomNode("DIV");
    f._qs[".attach"] = new DomNode("BUTTON");
    f._qs['input[type="file"]'] = new DomNode("INPUT");
  }
  getEl("#thread-drawer").hidden = true;
  getEl("#thread-scrim").hidden = true;
  getEl("#file-view").hidden = true;

  const storage = new Map();
  const doc = {
    documentElement: new DomNode("HTML"),
    body: new DomNode("BODY"),
    hidden: false,
    hasFocus: () => true,
    createElement: (tag) => new DomNode(tag),
    createDocumentFragment: () => new DomNode("#fragment"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener() {},
    removeEventListener() {},
  };

  const ctx = {
    console: { log() {}, info() {}, warn() {}, error() {} },
    document: doc,
    window: null,
    location: { hash: "#/calico", search: "", pathname: "/", origin: "http://127.0.0.1:7788", hostname: "127.0.0.1" },
    history: { state: {}, replaceState() {}, back() {} },
    navigator: { userAgent: "NodeTest", platform: "Linux" },
    localStorage: {
      getItem: (k) => (storage.has(k) ? storage.get(k) : null),
      setItem: (k, v) => storage.set(k, String(v)),
      removeItem: (k) => storage.delete(k),
    },
    innerWidth: 1440,
    innerHeight: 900,
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    requestAnimationFrame: (fn) => { fn(Date.now()); return 1; },
    cancelAnimationFrame() {},
    setTimeout: (fn) => { return 1; },
    clearTimeout() {},
    setInterval: () => 1,
    clearInterval() {},
    addEventListener() {},
    removeEventListener() {},
    dispatchEvent() { return true; },
    Event: typeof Event !== "undefined" ? Event : class { constructor(t) { this.type = t; } },
    CustomEvent: typeof CustomEvent !== "undefined" ? CustomEvent : class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    TextEncoder,
    TextDecoder,
    AbortController,
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    ResizeObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    EventSource: class { addEventListener() {} close() {} },
    fetch: async () => ({ ok: false, status: 401, json: async () => ({}), text: async () => "{}" }),
    URL,
    URLSearchParams,
    Date,
    Math,
    Map,
    Set,
    WeakMap,
    Array,
    Object,
    String,
    Number,
    Boolean,
    RegExp,
    JSON,
    Promise,
    Error,
    TypeError,
    Uint8Array,
    Intl,
    performance: { now: () => Date.now() },
    encodeURIComponent,
    decodeURIComponent,
    CSS: { escape: (s) => String(s).replace(/([^\w-])/g, "\\$1") },
    HTMLDialogElement: { prototype: {} },
    HTMLElement: DomNode,
    Element: DomNode,
    Node: DomNode,
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  vm.createContext(ctx);

  const hook = "\n  globalThis.__topicTest = { setSup: (s) => { sup = normSup(s); }, setState: (st) => { localState = st; state = mergedState(); }, setView: (v) => { view = v; }, resetChat: () => { older = []; pendingSays.length = 0; dismissedLocal.clear(); stickyRenderedQuotes.clear(); superBodyKey = ''; superSig = ''; }, computeReplyThreads, extractThreadWorkers, computeWorkerThreadMap, renderCalicoThreadsMenu, renderSuper, openThreadDrawer, syncThreadDrawer, closeThreadDrawer, getActiveThreadRoot: () => activeThreadRoot };\n})();";
  const lastIife = appSrc.lastIndexOf("})();");
  assert.ok(lastIife > 0, label + " should end with IIFE");
  const patched = appSrc.slice(0, lastIife) + hook;
  topicFixture.install(ctx);
  vm.runInContext(topicFixture.instrument(patched), ctx, { filename: label });
  vm.runInContext(webThreadSrc, ctx, { filename: label + ":thread" });

  const T = ctx.__topicTest;
  const now = Date.now();
  const ts = (minAgo) => new Date(now - minAgo * 60000).toISOString();

  // ── 1) Same topic unquoted merge (同 topic 无引用合流) ──
  const mergeEntries = [
    { id: "m1", role: "user", text: "处理下", at: ts(20), topic: "插件误报排查" },
    { id: "m2", role: "calico", text: "看图是规则冲突，正在排查。", at: ts(19), topic: "插件误报排查" },
    { id: "m3", role: "user", text: "今天吃什么？", at: ts(15) },
    { id: "m4", role: "calico", text: "可以吃面。", at: ts(14), re: { entry: "m3", who: "你", text: "今天吃什么？" } },
    { id: "m5", role: "user", text: "顺便把日志路径也打印一下", at: ts(10), topic: "  插件误报排查  " },
    { id: "m6", role: "calico", text: "已加上日志路径并复验通过。", at: ts(9), topic: "插件误报排查" },
  ];
  T.resetChat();
  T.setView("calico");
  T.setSup({ router: { status: "idle", alive: true }, entries: mergeEntries, workers: [] });
  const mergeInfo = T.computeReplyThreads(mergeEntries);
  const mergeTh = mergeInfo.threads.get("m1");
  assert.ok(mergeTh, label + ": merged topic thread exists at m1");
  assert.equal(mergeTh.title, "插件误报排查", label + ": title uses explicit topic");
  assert.equal(mergeTh.topic, "插件误报排查", label + ": topic preserved on thread object");
  assert.deepEqual(Array.from(mergeTh.list, (e) => e.id), ["m1", "m2", "m5", "m6"], label + ": unquoted follow-ups merge in chronological order");
  assert.equal(mergeTh.branchCount, 0, label + ": unquoted topic merge does not invent false branch count");
  assert.equal(mergeInfo.allMsgToRoot.get("m3"), "m3", label + ": unrelated message stays separate");
  assert.equal(mergeInfo.threads.has("m3"), false, label + ": 2-msg untagged Q&A stays out of threads pills");
  T.renderSuper({ force: true });
  const mergeHtml = getEl("#super-thread").innerHTML;
  assert.ok(!mergeHtml.includes("thread-entry") && !mergeHtml.includes("msg-foot"), label + ": Plan A removes bottom thread-entry bar");
  assert.equal((mergeHtml.match(/class="re(?:\s+[^"]*)?"/g) || []).length, 2, label + ": initial Calico topic msg m2 and topic-return m5 render lightweight topic bars while same-topic follow-up m6 omits duplicate bar");
  assert.ok(
    /<button type="button" class="re is-topic-bar" data-topic-tone="[0-5]" data-open-thread="m1" data-focus-msg="m5" aria-expanded="false" title="插件误报排查"><span class="re-topic-dot" aria-hidden="true"><\/span><span class="re-topic">插件误报排查<\/span><span class="re-tail"/.test(mergeHtml) &&
    !mergeHtml.includes('data-focus-msg="m5" data-goto="m2"') &&
    !/class="re(?:\s+[^"]*)?"[^>]*data-open-thread="m1" data-focus-msg="m6"/.test(mergeHtml) &&
    !mergeHtml.includes('<span class="re-snip">看图是规则冲突，正在排查。</span>'),
    label + ": unquoted topic-return m5 renders pure topic bar without fabricating a quote to m2, and consecutive m6 omits duplicate bar"
  );

  // ── 2) Vague root message upgrades naturally via later tagged reply + zero-rebuild drawer update ──
  const upInitEntries = [
    { id: "u1", role: "user", text: "处理下", at: ts(12) },
  ];
  T.resetChat();
  T.setSup({ router: { status: "idle", alive: true }, entries: upInitEntries, workers: [] });
  T.renderSuper({ force: true });
  T.openThreadDrawer("u1", "u1", "u1");
  const tdList = getEl("#td-list");
  const tdTitle = getEl("#td-title");
  assert.equal(tdTitle.textContent, "处理下", label + ": initial drawer title falls back to vague root text");
  assert.equal(tdList._tdPatchStats.fullRebuilds, 1, label + ": initial drawer mount = 1 fullRebuild");
  const u1NodeBefore = tdList.querySelector('.td-node[data-td-id="u1"]');
  assert.ok(u1NodeBefore, label + ": u1 DOM node mounted");

  // Later in the quote chain, u4 introduces topic (u1/u2/u3 still have NO topic field!).
  const upAfterEntries = [
    { id: "u1", role: "user", text: "处理下", at: ts(12) },
    { id: "u2", role: "calico", text: "我看下是什么问题。", at: ts(11), re: { entry: "u1", who: "你", text: "处理下" } },
    { id: "u3", role: "user", text: "这里还有报错栈。", at: ts(10), re: { entry: "u2", who: "Calico", text: "我看下是什么问题。" } },
    { id: "u4", role: "calico", text: "定位到了，是依赖冲突。", at: ts(9), re: { entry: "u3", who: "你", text: "这里还有报错栈。" }, topic: "构建依赖冲突排查" },
  ];
  T.setSup({ router: { status: "idle", alive: true }, entries: upAfterEntries, workers: [] });
  T.renderSuper({ force: true });
  const upInfo = T.computeReplyThreads(upAfterEntries);
  const upTh = upInfo.threads.get("u1");
  assert.ok(upTh, label + ": upgraded chain exists at root u1");
  assert.equal(upTh.title, "构建依赖冲突排查", label + ": vague root upgrades to chain's topic");
  assert.deepEqual(Array.from(upTh.list, (e) => e.id), ["u1", "u2", "u3", "u4"], label + ": entire quote chain upgrades together");
  assert.equal(tdTitle.textContent, "构建依赖冲突排查", label + ": open drawer title updates in-place");
  assert.equal(tdList._tdPatchStats.fullRebuilds, 1, label + ": drawer topic upgrade must NOT trigger fullRebuild");
  assert.equal(tdList.querySelector('.td-node[data-td-id="u1"]') === u1NodeBefore, true, label + ": existing u1 DOM node identity preserved without flicker");
  assert.ok(getEl("#calico-threads-list").innerHTML.includes("构建依赖冲突排查"), label + ": sidebar displays upgraded topic title");

  // 2b) Anchor migration: open focus drawer on unquoted follow-up u5 BEFORE it merges into u1's topic -> zero fullRebuild!
  const beforeMergeEntries = [
    ...upAfterEntries,
    { id: "u5", role: "user", text: "顺便把缓存脚本也查一下", at: ts(6) },
  ];
  T.setSup({ router: { status: "idle", alive: true }, entries: beforeMergeEntries, workers: [] });
  T.renderSuper({ force: true });
  T.openThreadDrawer("u5", "u5", "u5");
  const rebuildsBeforeAnchorMerge = tdList._tdPatchStats.fullRebuilds;
  const u5NodeBefore = tdList.querySelector('.td-node[data-td-id="u5"]');
  assert.ok(u5NodeBefore, label + ": u5 DOM node mounted");

  const afterMergeEntries = [
    ...upAfterEntries,
    { id: "u5", role: "user", text: "顺便把缓存脚本也查一下", at: ts(6), topic: "构建依赖冲突排查" },
    { id: "u6", role: "calico", text: "已经合并进同一排查线。", at: ts(5), re: { entry: "u5", who: "你", text: "顺便把缓存脚本也查一下" }, topic: "构建依赖冲突排查" },
  ];
  T.setSup({ router: { status: "idle", alive: true }, entries: afterMergeEntries, workers: [] });
  T.renderSuper({ force: true });
  assert.equal(T.getActiveThreadRoot(), "u1", label + ": activeThreadRoot migrates smoothly from u5 to u1");
  assert.equal(tdTitle.textContent, "构建依赖冲突排查", label + ": migrated drawer title updates in-place");
  assert.equal(tdList._tdPatchStats.fullRebuilds, rebuildsBeforeAnchorMerge, label + ": anchor merge upgrade reuses incremental patch without fullRebuild");
  assert.equal(tdList._tdPatchStats.lastRemoved, 0, label + ": anchor merge removes 0 existing drawer nodes");
  assert.equal(tdList._tdPatchStats.lastAdded, 5, label + ": anchor merge prepends u1..u4 and appends u6");
  assert.equal(tdList._tdPatchStats.lastUpdated, 1, label + ": only u5 updates to drop its former 起点 badge");
  assert.ok(tdList.querySelector('.td-node[data-td-id="u1"]')?.innerHTML.includes("起点"), label + ": merged root u1 carries 起点 badge");
  assert.ok(!tdList.querySelector('.td-node[data-td-id="u5"]')?.innerHTML.includes("起点"), label + ": merged follow-up u5 drops 起点 badge");
  T.closeThreadDrawer({ immediate: true });

  // ── 3) Omitted topic 100% fallback to quote chain + worker report + peer thread ──
  const legacyEntries = [
    { id: "l1", role: "user", text: "排查分页排序抖动", at: ts(30) },
    { id: "l2", role: "calico", text: "已派 wk-legacy 去定位。", at: ts(29), re: { entry: "l1", who: "你", text: "排查分页排序抖动" } },
    { id: "l3", role: "calico", text: "wk-legacy 查完并补好单测了。", at: ts(25), re: { worker: "wk-legacy", who: "wk-legacy", text: "fixed" } },
    { id: "p1", role: "calico", ref: "peer:pal1:sync", text: "好友来信：同步接口变更", at: ts(20) },
    { id: "p2", role: "calico", ref: "peer:pal1:sync", text: "已确认兼容，回复对方。", at: ts(18) },
    { id: "p3", role: "calico", ref: "peer:pal1:sync", text: "对方已收到确认。", at: ts(16) },
    { id: "q1", role: "user", text: "两轮普通问答", at: ts(10) },
    { id: "q2", role: "calico", text: "简单回答一下。", at: ts(9), re: { entry: "q1", who: "你", text: "两轮普通问答" } },
  ];
  T.resetChat();
  T.setSup({
    router: { status: "idle", alive: true },
    entries: legacyEntries,
    workers: [{ name: "wk-legacy", kind: "codex", status: "done", ended: true, created_at: ts(29) }],
  });
  const legInfo = T.computeReplyThreads(legacyEntries);
  assert.deepEqual(Array.from(legInfo.threads.get("l1")?.list || [], (e) => e.id), ["l1", "l2", "l3"], label + ": untagged worker-report folds into quote root l1");
  assert.equal(legInfo.threads.get("l1")?.title, "排查分页排序抖动", label + ": untagged title derived from root text");
  assert.deepEqual(Array.from(legInfo.threads.get("p1")?.list || [], (e) => e.id), ["p1", "p2", "p3"], label + ": untagged peer thread groups cleanly");
  assert.equal(legInfo.threads.has("q1"), false, label + ": untagged 2-msg Q&A stays hidden from main thread pill");

  // ── 4) Linked Worker.Topic counts into 「X 个在跑」, worker-report folding & sidebar map ──
  const wkEntries = [
    { id: "w1", role: "user", text: "处理下", at: ts(15), topic: "插件误报排查" },
    { id: "w2", role: "calico", text: "已安排两位同事并行排查。", at: ts(14), re: { entry: "w1", who: "你", text: "处理下" }, topic: "插件误报排查" },
    // Unrelated summary mentioning wk-alpha by text should NOT steal wk-alpha from its explicit Worker.Topic!
    { id: "s1", role: "user", text: "早报汇总一下进度", at: ts(12) },
    { id: "s2", role: "calico", text: "早报：wk-alpha 正在忙别的，其他一切正常。", at: ts(11), re: { entry: "s1", who: "你", text: "早报汇总一下进度" } },
    { id: "s3", role: "user", text: "好的知道了", at: ts(10), re: { entry: "s2", who: "Calico", text: "早报" } },
    // Later worker report from wk-beta WITHOUT explicit e.topic folds into 插件误报排查 via Worker.Topic!
    { id: "w3", role: "calico", text: "第二路排查完成，确认无回归。", at: ts(3), re: { worker: "wk-beta", who: "wk-beta", text: "done" } },
  ];
  const wkWorkers = [
    { name: "wk-alpha", kind: "codex", status: "working", pane_id: "w1:p1", topic: "插件误报排查", created_at: ts(14) },
    { name: "wk-beta", kind: "claude", status: "starting", pane_id: "w2:p1", topic: "插件误报排查", created_at: ts(13) },
    { name: "wk-other", kind: "codex", status: "working", pane_id: "w3:p1", topic: "其他事项", created_at: ts(12) },
  ];
  const wkAgents = [
    { pane_id: "w1:p1", name: "wk-alpha", kind: "codex", status: "working", is_agent: true },
    { pane_id: "w2:p1", name: "wk-beta", kind: "claude", status: "working", is_agent: true },
    { pane_id: "w3:p1", name: "wk-other", kind: "codex", status: "working", is_agent: true },
    // Standalone non-worker herdr agent with matching guessed topic must NOT pollute Calico worker count!
    { pane_id: "w9:p1", name: "claude-standalone", kind: "claude", status: "working", is_agent: true, topic: "插件误报排查" },
  ];
  T.resetChat();
  T.setState({ agents: wkAgents, workspaces: [], panes: [] });
  T.setSup({ router: { status: "idle", alive: true }, entries: wkEntries, workers: wkWorkers });
  T.renderSuper({ force: true });

  const wkInfo = T.computeReplyThreads(wkEntries);
  const wkTh = wkInfo.threads.get("w1");
  assert.ok(wkTh, label + ": worker topic thread exists at w1");
  assert.deepEqual(Array.from(wkTh.list, (e) => e.id), ["w1", "w2", "w3"], label + ": untagged report from worker with Worker.Topic folds into topic thread");
  const extracted = T.extractThreadWorkers(wkTh, wkInfo, wkEntries);
  assert.deepEqual(Array.from(extracted, (x) => x.name).sort(), ["wk-alpha", "wk-beta"], label + ": extractThreadWorkers picks both Worker.Topic workers and ignores unrelated/standalone agents");

  const sideHtml = getEl("#calico-threads-list").innerHTML;
  const sideItems = sideHtml.match(/<button[^>]*class="th-pop-item[\s\S]*?<\/button>/g) || [];
  const topicRow = sideItems.find((h) => h.includes('data-th-pick="w1"')) || "";
  assert.ok(topicRow.includes("插件误报排查"), label + ": sidebar row shows explicit topic title: " + topicRow);
  assert.ok(topicRow.includes('data-th-active="1"') && !topicRow.includes("2 个在跑") && !topicRow.includes("th-pop-meta"), label + ": sidebar row marks active topic without redundant 3rd-line worker count: " + topicRow);

  const wtMap = T.computeWorkerThreadMap(wkInfo, wkEntries);
  assert.equal(wtMap.get("wk-alpha")?.rootId, "w1", label + ": explicit Worker.Topic beats accidental text mention in unrelated thread");
  assert.equal(wtMap.get("wk-beta")?.rootId, "w1", label + ": second Worker.Topic maps to topic thread w1");

  // Once both workers end, topic naturally sinks into 历史话题 (inactive).
  T.setState({ agents: [], workspaces: [], panes: [] });
  T.setSup({
    router: { status: "idle", alive: true },
    entries: wkEntries,
    workers: wkWorkers.map((w) => ({ ...w, status: "gone", ended: true })),
  });
  T.renderSuper({ force: true });
  const settledRow = (getEl("#calico-threads-list").innerHTML.match(/<button[^>]*class="th-pop-item[\s\S]*?<\/button>/g) || []).find((h) => h.includes('data-th-pick="w1"')) || "";
  assert.ok(settledRow.includes("is-inactive") && !settledRow.includes('data-th-active="1"'), label + ": settled topic sinks naturally into 历史话题: " + settledRow);

  // ── 4b) Cross-topic hidden worker-report fallback & single-msg named-topic interjection ──
  // A) Cross-topic hidden worker report falls back to normal topic header (bypasses isWorkerQuote) and survives sticky/in-place count upgrades.
  const hrEntries = [
    { id: "hr1", role: "user", text: "排查一下插件误报", at: ts(25), topic: "插件误报排查" },
    { id: "hr2", role: "calico", text: "已派 wk-lint 去核对规则。", at: ts(24), re: { entry: "hr1", who: "你", text: "排查一下插件误报" }, topic: "插件误报排查" },
    { id: "hr_o1", role: "user", text: "今天天气怎么样？", at: ts(20) },
    { id: "hr_o2", role: "calico", text: "晴转多云。", at: ts(19), re: { entry: "hr_o1", who: "你", text: "今天天气怎么样？" } },
    { id: "hr_ev", role: "event", ref: "wk-lint", tone: "done", kind: "worker_report", hidden: true, text: "wk-lint 回报：规则边界已修复", at: ts(15) },
    { id: "hr3", role: "calico", text: "规则边界已修复，验证通过。", at: ts(14), re: { entry: "hr_ev", worker: "wk-lint", who: "wk-lint", text: "规则边界已修复" }, topic: "插件误报排查" },
  ];
  T.resetChat();
  T.setSup({
    router: { status: "idle", alive: true },
    entries: hrEntries,
    workers: [{ name: "wk-lint", kind: "codex", status: "done", ended: true, origin_entry: "hr1", topic: "插件误报排查", created_at: ts(24) }],
  });
  const hrInfo = T.computeReplyThreads(hrEntries);
  assert.equal(hrInfo.workerReportOf.has("hr3"), true, label + ": hr3 is recorded in workerReportOf");
  T.renderSuper({ force: true });
  const hrHtml = getEl("#super-thread").innerHTML;
  assert.ok(!hrHtml.includes('data-goto="hr_ev"') && !hrHtml.includes("wk-lint 回报：") && !hrHtml.includes('<div class="re"'), label + ": hidden worker report does not render raw event link or empty div.re");
  assert.ok(
    /<button type="button" class="re is-topic-bar" data-topic-tone="[0-5]" data-open-thread="hr1" data-focus-msg="hr3" aria-expanded="false" title="插件误报排查"><span class="re-topic-dot" aria-hidden="true"><\/span><span class="re-topic">插件误报排查<\/span><span class="re-tail" aria-hidden="true"><svg/.test(hrHtml) &&
    !hrHtml.includes('data-goto="hr2"') && !hrHtml.includes('<span class="re-snip">已派 wk-lint 去核对规则。</span>'),
    label + ": cross-topic hidden worker-report reply renders lightweight pure topic header bypassing isWorkerQuote without fabricating prevInTh quote: " + hrHtml
  );
  // Follow-up reply in the same topic keeps hr3's pure topic header without reverting to worker quote or adding legacy numeric count.
  const hrEntries2 = [
    ...hrEntries,
    { id: "hr4", role: "user", text: "收到，辛苦。", at: ts(13), re: { entry: "hr3", who: "Calico", text: "规则边界已修复，验证通过。" }, topic: "插件误报排查" },
  ];
  T.setSup({
    router: { status: "idle", alive: true },
    entries: hrEntries2,
    workers: [{ name: "wk-lint", kind: "codex", status: "done", ended: true, origin_entry: "hr1", topic: "插件误报排查", created_at: ts(24) }],
  });
  T.renderSuper();
  const hrHtml2 = getEl("#super-thread").innerHTML;
  assert.equal((hrHtml2.match(/class="re(?:\s+[^"]*)?"/g) || []).length, 2, label + ": hr2 and topic-return hr3 show pure topic headers while adjacent user reply hr4 stays silent");
  assert.ok(
    /<button type="button" class="re is-topic-bar" data-topic-tone="[0-5]" data-open-thread="hr1" data-focus-msg="hr3" aria-expanded="false" title="插件误报排查"><span class="re-topic-dot" aria-hidden="true"><\/span><span class="re-topic">插件误报排查<\/span><span class="re-tail" aria-hidden="true"><svg/.test(hrHtml2) &&
    !/class="re(?:\s+[^"]*)?"[^>]*data-open-thread="hr1" data-focus-msg="hr4"/.test(hrHtml2),
    label + ": incremental refresh preserves hr3 pure topic bar without regressing into isWorkerQuote or legacy count"
  );

  // B) Cross-topic hidden worker report in an untagged multi-msg thread also falls back cleanly to its origin thread header.
  const huEntries = [
    { id: "hu1", role: "user", text: "排查缓存命中率下降", at: ts(25) },
    { id: "hu2", role: "calico", text: "已派 wk-cache 去查热点 key。", at: ts(24), re: { entry: "hu1", who: "你", text: "排查缓存命中率下降" } },
    { id: "hu_o1", role: "user", text: "顺便问下文档在哪", at: ts(20) },
    { id: "hu_o2", role: "calico", text: "在 docs/ 目录。", at: ts(19), re: { entry: "hu_o1", who: "你", text: "顺便问下文档在哪" } },
    { id: "hu_ev", role: "event", ref: "wk-cache", tone: "done", kind: "worker_report", hidden: true, text: "wk-cache 回报：找到预热缺失", at: ts(15) },
    { id: "hu3", role: "calico", text: "已补上预热逻辑，命中率恢复正常。", at: ts(14), re: { entry: "hu_ev", worker: "wk-cache", who: "wk-cache", text: "找到预热缺失" } },
  ];
  T.resetChat();
  T.setSup({
    router: { status: "idle", alive: true },
    entries: huEntries,
    workers: [{ name: "wk-cache", kind: "codex", status: "done", ended: true, origin_entry: "hu1", created_at: ts(24) }],
  });
  T.renderSuper({ force: true });
  const huHtml = getEl("#super-thread").innerHTML;
  assert.ok(
    /<button type="button" class="re is-topic-bar" data-topic-tone="[0-5]" data-open-thread="hu1" data-focus-msg="hu3" aria-expanded="false" title="排查缓存命中率下降"><span class="re-topic-dot" aria-hidden="true"><\/span><span class="re-topic">排查缓存命中率下降<\/span><span class="re-tail" aria-hidden="true"><svg/.test(huHtml) &&
    !huHtml.includes('data-goto="hu2"') && !huHtml.includes('data-goto="hu_ev"') && !huHtml.includes("找到预热缺失") && !huHtml.includes('<div class="re"'),
    label + ": untagged cross-topic hidden worker report falls back to pure origin thread header without fabricating prevInTh quote: " + huHtml
  );

  // C) Same-topic continuous hidden worker report omits duplicate header (initial hs2 shows topic bar, consecutive hs3 stays silent).
  const hsEntries = [
    { id: "hs1", role: "user", text: "查下构建依赖冲突", at: ts(12), topic: "构建依赖冲突" },
    { id: "hs2", role: "calico", text: "已派 wk-dep 去排查。", at: ts(11), re: { entry: "hs1", who: "你", text: "查下构建依赖冲突" }, topic: "构建依赖冲突" },
    { id: "hs_ev", role: "event", ref: "wk-dep", tone: "done", kind: "worker_report", hidden: true, text: "wk-dep 回报：锁文件已对齐", at: ts(10) },
    { id: "hs3", role: "calico", text: "锁文件已对齐，构建恢复正常。", at: ts(9), re: { entry: "hs_ev", worker: "wk-dep", who: "wk-dep", text: "锁文件已对齐" }, topic: "构建依赖冲突" },
  ];
  T.resetChat();
  T.setSup({
    router: { status: "idle", alive: true },
    entries: hsEntries,
    workers: [{ name: "wk-dep", kind: "codex", status: "done", ended: true, origin_entry: "hs1", topic: "构建依赖冲突", created_at: ts(11) }],
  });
  T.renderSuper({ force: true });
  const hsHtml = getEl("#super-thread").innerHTML;
  assert.equal((hsHtml.match(/class="re(?:\s+[^"]*)?"/g) || []).length, 1, label + ": initial hs2 renders topic bar and same-topic hs3 omits duplicate top bar");
  assert.ok(!/class="re(?:\s+[^"]*)?"[^>]*data-open-thread="hs1" data-focus-msg="hs3"/.test(hsHtml), label + ": same-topic continuous hidden worker report hs3 omits duplicate top bar");

  // D) Standalone hidden worker report without prior messages: untagged stays silent (never empty div.re), named topic surfaces light header.
  const hdUntaggedEntries = [
    { id: "hd1", role: "user", text: "今天吃什么？", at: ts(15) },
    { id: "hd2", role: "calico", text: "可以吃面。", at: ts(14), re: { entry: "hd1", who: "你", text: "今天吃什么？" } },
    { id: "hd_ev1", role: "event", ref: "wk-solo", tone: "done", kind: "worker_report", hidden: true, text: "wk-solo 回报：清理完毕", at: ts(10) },
    { id: "hd3", role: "calico", text: "临时目录清理完毕。", at: ts(9), re: { entry: "hd_ev1", worker: "wk-solo", who: "wk-solo", text: "清理完毕" } },
  ];
  T.resetChat();
  T.setSup({
    router: { status: "idle", alive: true },
    entries: hdUntaggedEntries,
    workers: [{ name: "wk-solo", kind: "codex", status: "done", ended: true, created_at: ts(11) }],
  });
  T.renderSuper({ force: true });
  const hdUntaggedHtml = getEl("#super-thread").innerHTML;
  assert.equal((hdUntaggedHtml.match(/class="re"/g) || []).length, 0, label + ": untagged standalone hidden worker report renders nothing (never empty div.re)");

  const hdNamedEntries = [
    { id: "hd1", role: "user", text: "今天吃什么？", at: ts(15) },
    { id: "hd2", role: "calico", text: "可以吃面。", at: ts(14), re: { entry: "hd1", who: "你", text: "今天吃什么？" } },
    { id: "hd_ev2", role: "event", ref: "wk-nightly", tone: "done", kind: "worker_report", hidden: true, text: "wk-nightly 回报：巡检全绿", at: ts(10) },
    { id: "hd4", role: "calico", text: "夜间巡检全绿，无异常。", at: ts(9), re: { entry: "hd_ev2", worker: "wk-nightly", who: "wk-nightly", text: "巡检全绿" } },
  ];
  T.resetChat();
  T.setSup({
    router: { status: "idle", alive: true },
    entries: hdNamedEntries,
    workers: [{ name: "wk-nightly", kind: "codex", status: "done", ended: true, topic: "夜间巡检", created_at: ts(11) }],
  });
  T.renderSuper({ force: true });
  const hdNamedHtml = getEl("#super-thread").innerHTML;
  assert.ok(
    /<button type="button" class="re is-topic-bar" data-topic-tone="[0-5]" data-open-thread="hd4" data-focus-msg="hd4" aria-expanded="false" title="夜间巡检"><span class="re-topic-dot" aria-hidden="true"><\/span><span class="re-topic">夜间巡检<\/span><span class="re-tail" aria-hidden="true"><svg/.test(hdNamedHtml) &&
    !hdNamedHtml.includes('<div class="re"'),
    label + ": named 1-msg hidden worker report surfaces light topic header with chevron tail without empty div.re: " + hdNamedHtml
  );

  // E) Single-message named topic cross-topic interjection (Calico, no e.re) + same-topic omission + guardrails.
  // E1: First named-topic Calico message surfaces lightweight topic bar (话题名 >).
  T.resetChat();
  T.setSup({
    router: { status: "idle", alive: true },
    entries: [{ id: "sf1", role: "calico", text: "早安，今天一切正常。", at: ts(5), topic: "晨间简报" }],
    workers: [],
  });
  T.renderSuper({ force: true });
  assert.equal((getEl("#super-thread").innerHTML.match(/class="re is-topic-bar"/g) || []).length, 1, label + ": first named-topic Calico message shows lightweight topic bar");

  // E2: Calico interjects a 1-msg named topic after another topic -> light header; consecutive same-topic reply omits duplicate bar.
  const smEntries = [
    { id: "sm1", role: "user", text: "今天吃什么？", at: ts(15) },
    { id: "sm2", role: "calico", text: "可以吃面。", at: ts(14), re: { entry: "sm1", who: "你", text: "今天吃什么？" } },
    { id: "sm3", role: "calico", text: "夜间构建全部通过，零告警。", at: ts(10), topic: "夜间构建巡检" },
  ];
  T.resetChat();
  T.setSup({ router: { status: "idle", alive: true }, entries: smEntries, workers: [] });
  T.renderSuper({ force: true });
  const smHtml1 = getEl("#super-thread").innerHTML;
  assert.equal((smHtml1.match(/class="re(?:\s+[^"]*)?"/g) || []).length, 1, label + ": single-msg named topic interjection renders one light header");
  assert.ok(
    /<button type="button" class="re is-topic-bar" data-topic-tone="[0-5]" data-open-thread="sm3" data-focus-msg="sm3" aria-expanded="false" title="夜间构建巡检"><span class="re-topic-dot" aria-hidden="true"><\/span><span class="re-topic">夜间构建巡检<\/span><span class="re-tail" aria-hidden="true"><svg/.test(smHtml1) &&
    !smHtml1.includes("is-topic-header"),
    label + ": single-msg named topic interjection uses lightweight pure topic bar: " + smHtml1
  );
  T.openThreadDrawer("sm3", "sm3", "sm3");
  assert.equal(T.getActiveThreadRoot(), "sm3", label + ": clicking 1-msg named topic header opens focus drawer");
  assert.equal(tdTitle.textContent, "夜间构建巡检", label + ": 1-msg named topic drawer displays topic title");
  T.closeThreadDrawer({ immediate: true });

  // Consecutive same-topic Calico reply omits duplicate bar and tightens into .is-same-topic.
  T.setSup({
    router: { status: "idle", alive: true },
    entries: [
      ...smEntries,
      { id: "sm4", role: "calico", text: "详细耗时已归档。", at: ts(9), topic: "夜间构建巡检" },
    ],
    workers: [],
  });
  T.renderSuper();
  const smHtml2 = getEl("#super-thread").innerHTML;
  assert.equal((smHtml2.match(/class="re(?:\s+[^"]*)?"/g) || []).length, 1, label + ": consecutive same-topic reply sm4 omits duplicate topic bar");
  assert.ok(
    /<button type="button" class="re is-topic-bar" data-topic-tone="[0-5]" data-open-thread="sm3" data-focus-msg="sm3" aria-expanded="false" title="夜间构建巡检"><span class="re-topic-dot" aria-hidden="true"><\/span><span class="re-topic">夜间构建巡检<\/span><span class="re-tail" aria-hidden="true"><svg/.test(smHtml2) &&
    smHtml2.includes('class="say cont is-same-topic"'),
    label + ": sm3 keeps clean count-free topic chevron while sm4 tightens as .is-same-topic: " + smHtml2
  );

  // E3: User starting a new named topic after another topic does not sprout a header above user's own bubble.
  T.resetChat();
  T.setSup({
    router: { status: "idle", alive: true },
    entries: [
      { id: "su1", role: "user", text: "今天天气如何？", at: ts(15) },
      { id: "su2", role: "calico", text: "晴天。", at: ts(14), re: { entry: "su1", who: "你", text: "今天天气如何？" } },
      { id: "su3", role: "user", text: "帮我查下日志", at: ts(10), topic: "日志排查" },
    ],
    workers: [],
  });
  T.renderSuper({ force: true });
  assert.equal((getEl("#super-thread").innerHTML.match(/class="re"/g) || []).length, 0, label + ": user-started 1-msg named topic stays silent");
}

{
  const tgt = { label: "web/app.js", file: path.join(rootDir, "web", "app.js") };
  runSuite(tgt.label, require(path.resolve(rootDir, "scripts/web-bundle.cjs")).readWebAsset(tgt.file));
}

// ── 5) web/cache.js preserves optional topic & origin_entry in offline snapshot ──
const cacheSrc = fs.readFileSync(path.join(rootDir, "web", "cache.js"), "utf8");
const cStore = new Map();
const cCtx = {
  window: null,
  location: { origin: "http://127.0.0.1:7788", protocol: "http:", host: "127.0.0.1:7788" },
  localStorage: {
    getItem: (k) => (cStore.has(k) ? cStore.get(k) : null),
    setItem: (k, v) => cStore.set(k, String(v)),
    removeItem: (k) => cStore.delete(k),
    get length() { return cStore.size; },
    key: (i) => [...cStore.keys()][i] ?? null,
  },
  TextEncoder,
  URL,
  Date,
  Math,
  JSON,
  Object,
  Array,
  String,
  Number,
  Boolean,
  Uint8Array,
  Uint32Array,
  DataView,
  setTimeout: (fn) => { fn(); return 1; },
  clearTimeout() {},
};
cCtx.window = cCtx;
vm.createContext(cCtx);
vm.runInContext(cacheSrc, cCtx, { filename: "web/cache.js" });
const cacheApi = cCtx.__calicoCache;
assert.ok(cacheApi, "web/cache.js exposes __calicoCache");
const wr = cacheApi.writeNow({
  sup: {
    entries: [{ id: "e1", role: "user", text: "处理下", at: new Date().toISOString(), topic: "插件误报排查" }],
    workers: [{ name: "wk-1", status: "working", topic: "插件误报排查", origin_entry: "e1" }],
  },
}, { token: "tok-1" });
assert.equal(wr?.ok, true, "cache.js writeNow succeeds");
const loadedSnap = cacheApi.read({ token: "tok-1" });
assert.equal(loadedSnap?.sup?.entries?.[0]?.topic, "插件误报排查", "cache.js preserves entry.topic");
assert.equal(loadedSnap?.sup?.workers?.[0]?.topic, "插件误报排查", "cache.js preserves worker.topic");
assert.equal(loadedSnap?.sup?.workers?.[0]?.origin_entry, "e1", "cache.js preserves worker.origin_entry");

console.log("OK");
`
	out, err := runTopicNodeScript(t, "", jsTest, root)
	if err != nil {
		t.Fatalf("router topic web UI contract test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK") {
		t.Fatalf("unexpected JS test output: %s", string(out))
	}
}
