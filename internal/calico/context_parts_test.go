package calico

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// partsLine renders parts as "name=tokens[item item]", for one readable comparison.
func partsLine(p contextParts) string {
	var out []string
	for _, x := range p.Parts {
		s := fmt.Sprintf("%s=%d", x.Name, x.Tokens)
		if len(x.Items) > 0 {
			var items []string
			for _, it := range x.Items {
				items = append(items, fmt.Sprintf("%s:%d", it.Name, it.Tokens))
			}
			s += "[" + strings.Join(items, " ") + "]"
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

func contextLog(t *testing.T, lines ...any) string {
	t.Helper()
	var sb strings.Builder
	for _, l := range lines {
		b, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		sb.Write(append(b, '\n'))
	}
	path := filepath.Join(t.TempDir(), "log.jsonl")
	if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

type obj = map[string]any

func TestEstimateTokens(t *testing.T) {
	t.Parallel()
	for s, want := range map[string]int{"": 0, "a": 1, "abcdefgh": 2, "上下文": 2, "abcd上下文": 3} {
		if got := estimateTokens(s); got != want {
			t.Errorf("estimateTokens(%q) = %d, want %d", s, got, want)
		}
	}
}

// A Claude Code log: the latest request's prompt and tools, what the
// conversation lists as last listed (again after a compaction), the memory
// files through it, and the rest of the total as the conversation.
func TestContextPartsClaude(t *testing.T) {
	t.Parallel()
	att := func(v obj) obj { return obj{"type": "attachment", "attachment": v} }
	shape := func(prompt string, tools ...string) obj {
		list := []obj{}
		for _, n := range tools {
			list = append(list, obj{"name": n})
		}
		return obj{"type": "api-request-shape", "shape": obj{"system": []obj{{"type": "text", "text": prompt}}, "tools": list}}
	}
	usage := func(in int, side bool) obj {
		return obj{"type": "assistant", "isSidechain": side, "message": obj{"usage": obj{"input_tokens": in, "output_tokens": 10}}}
	}
	text := func(tokens int) string { return strings.Repeat("abcd", tokens) }
	skill := func(name string, tokens int) string { return "- " + name + ": " + text(tokens)[len(name)+5:] + "\n" } // as many tokens in all
	before := []any{
		att(obj{"type": "agent_listing_delta", "isInitial": true, "addedTypes": []string{"Explore", "Plan"}, "addedLines": []string{text(30), text(20)}}),
		att(obj{"type": "mcp_instructions_delta", "addedNames": []string{"docs"}, "addedBlocks": []string{text(15)}}),
		att(obj{"type": "skill_listing", "isInitial": true, "content": skill("small", 10) + skill("team:big", 40) + "- not a name: more of big\n"}),
		att(obj{"type": "instructions", "files": []obj{{"path": "/p/CLAUDE.md", "content": text(25)}, {"path": "/p/old.md", "content": text(9)}, {"path": "/p/MEMORY.md", "content": text(1)}}}),
		att(obj{"type": "instructions", "changed": true, "files": []obj{{"path": "/p/MEMORY.md", "content": text(3)}}, "removed": []string{"/p/old.md"}}), // a resume logs what changed
		shape(text(500), "Old"),
		shape(text(100), "Bash", "mcp__docs__find"),
		usage(990, false),
		usage(5, true), // a sub-agent's
		obj{"type": "user", "message": obj{"content": `quotes "api-request-shape" and "usage"`}},
	}
	c := scanContextLog(newTranscript(contextLog(t, before...), "claude"))
	got := c.parts(c.usage.Used, 1000)
	if want := "messages=739 tools=4[Bash:4] system=100 skills=57[team:big:47 small:10] files=28[/p/CLAUDE.md:25 /p/MEMORY.md:3] mcp=7[docs · find:7] agents=50[Explore:30 Plan:20] mcp_notes=15[docs:15]"; partsLine(got) != want || got.Used != 1000 || !got.Estimated || got.NoTools {
		t.Fatalf("parts = %s (%+v)\nwant    %s", partsLine(got), got, want)
	}

	// Compacted: nothing is known until the next request, whose listings replace the old ones.
	after := append(before, obj{"type": "system", "subtype": "compact_boundary", "timestamp": "2026-12-30T10:00:00Z"})
	c = scanContextLog(newTranscript(contextLog(t, after...), "claude"))
	if got := c.parts(c.usage.Used, 1000); got.Parts != nil || c.compactedAt == 0 {
		t.Fatalf("just compacted = %+v at %d", got, c.compactedAt)
	}
	after = append(after,
		att(obj{"type": "skill_listing", "isInitial": true, "content": skill("small", 10)}),
		att(obj{"type": "agent_listing_delta", "addedTypes": []string{"Explore"}, "addedLines": []string{text(30)}}),
		usage(190, false))
	c = scanContextLog(newTranscript(contextLog(t, after...), "claude"))
	if got, want := partsLine(c.parts(c.usage.Used, 1000)), "messages=21 tools=4[Bash:4] system=100 skills=10[small:10] files=28[/p/CLAUDE.md:25 /p/MEMORY.md:3] mcp=7[docs · find:7] agents=30[Explore:30]"; got != want {
		t.Fatalf("after a compaction = %s\nwant %s", got, want)
	}

	// The estimate past the total is scaled to it: the parts always add up.
	scaled, sum := c.parts(100, 1000), 0
	for _, p := range scaled.Parts {
		sum += p.Tokens
	}
	if sum != 100 {
		t.Fatalf("scaled parts add up to %d: %s", sum, partsLine(scaled))
	}

	// A log without what was sent (an older Claude Code): the total alone.
	c = scanContextLog(newTranscript(contextLog(t, usage(990, false)), "claude"))
	if got := c.parts(c.usage.Used, 1000); got.Parts != nil || got.Used != 1000 || got.Estimated {
		t.Fatalf("no fixed parts logged = %+v", got)
	}
}

// A Codex log: its system prompt counts once though logged twice, its tools by
// name; a compaction starts over from its replacement history; a fork without
// tools says so.
func TestContextPartsCodex(t *testing.T) {
	t.Parallel()
	text := func(tokens int) string { return strings.Repeat("abcd", tokens) }
	item := func(p obj) obj { return obj{"type": "response_item", "payload": p} }
	msg := func(role string, texts ...string) obj {
		content := []obj{}
		for _, x := range texts {
			content = append(content, obj{"type": "input_text", "text": x})
		}
		return obj{"type": "message", "role": role, "content": content}
	}
	count := func(n int) obj {
		return obj{"type": "event_msg", "payload": obj{"type": "token_count", "info": obj{"last_token_usage": obj{"total_tokens": n}, "model_context_window": 258400}}}
	}
	meta := obj{"type": "session_meta", "payload": obj{"base_instructions": obj{"text": text(100)}}}
	tools := obj{"type": "additional_tools", "role": "developer", "tools": []obj{
		{"type": "namespace", "name": "functions", "tools": []obj{{"name": "exec"}, {"name": "wait", "description": text(10)}}},
		{"type": "namespace", "name": "mcp__docs", "tools": []obj{{"name": "find"}}},
	}}
	fixed := []obj{
		msg("developer", text(100), "## Memory\n"+text(20), "<skills_instructions>\nUse them.\n- `r0` = `/skills`\n- lint: "+text(30), "<permissions instructions>"+text(5)),
		msg("user", "# AGENTS.md\n"+text(40), "<environment_context>"+text(50)),
	}
	log := []any{meta, item(tools), item(fixed[0]), item(fixed[1]), item(msg("user", text(60))), count(1000)}
	const want = "tools=22[wait:18 exec:4] system=100 skills=45[lint:32 :13] files=43[AGENTS.md:43] mcp=4[docs · find:4] memory=23 permissions=12"
	check := func(what string, log []any, used int, want string, noTools bool) {
		t.Helper()
		c := scanContextLog(newTranscript(contextLog(t, log...), "codex"))
		got := c.parts(c.usage.Used, c.usage.Window)
		if partsLine(got) != want || got.Used != used || got.Window != 258400 || !got.Estimated || got.NoTools != noTools {
			t.Fatalf("%s = %s (used %d window %d no tools %v)\nwant %s", what, partsLine(got), got.Used, got.Window, got.NoTools, want)
		}
	}
	check("a session", log, 1000, "messages=751 "+want, false)
	check("a compacted one", append(log,
		obj{"type": "compacted", "timestamp": "2026-12-30T10:00:00Z", "payload": obj{"replacement_history": []obj{tools, fixed[0], fixed[1]}}}, count(400)),
		400, "messages=151 "+want, false)
	check("a tools update", append(log, item(msg("developer", "This is an incremental tools update. Previously declared tools remain available")),
		item(obj{"type": "additional_tools", "tools": []obj{{"type": "namespace", "name": "functions", "tools": []obj{{"name": "wait"}}}}})),
		1000, "messages=765 tools=8[exec:4 wait:4]"+strings.TrimPrefix(want, "tools=22[wait:18 exec:4]"), false)
	check("a fork", []any{meta, meta, item(fixed[1]), count(500)}, 500, "messages=357 system=100 files=43[AGENTS.md:43]", true)
}

// A fork that keeps only its own lines has the fixed parts, and until its first
// turn the total, in the log it continues.
func TestContextPartsCodexFork(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	line := func(typ string, p obj) string {
		b, _ := json.Marshal(obj{"type": typ, "payload": p})
		return string(b)
	}
	parent, off := cxRollout(t, home, cxP, cxMeta(cxP, "", "", 0, 0),
		line("response_item", obj{"type": "additional_tools", "tools": []obj{{"name": "exec"}}}),
		line("response_item", obj{"type": "message", "role": "user", "content": []obj{{"type": "input_text", "text": "# AGENTS.md\n" + strings.Repeat("abcd", 40)}}}),
		line("session_meta", obj{"base_instructions": obj{"text": strings.Repeat("abcd", 100)}}),
		line("event_msg", obj{"type": "token_count", "info": obj{"last_token_usage": obj{"total_tokens": 1000}, "model_context_window": 258400}}),
		line("event_msg", obj{"type": "token_count", "info": obj{"last_token_usage": obj{"total_tokens": 7000}, "model_context_window": 258400}}))
	child, _ := cxRollout(t, home, cxC, cxMeta(cxC, cxP, cxP, 5, off[5]), cxSettings)
	for path, want := range map[string]string{
		child:  "messages=853 tools=4[exec:4] system=100 files=43[AGENTS.md:43]",
		parent: "messages=6853 tools=4[exec:4] system=100 files=43[AGENTS.md:43]",
	} {
		c := scanContextLog(newTranscript(path, "codex"))
		if got := c.parts(c.usage.Used, c.usage.Window); partsLine(got) != want || got.NoTools {
			t.Errorf("%s = %s (no tools %v)\nwant %s", filepath.Base(path), partsLine(got), got.NoTools, want)
		}
	}
}

// Antigravity counts its parts itself. Its chat carries the total, which its
// log lacks, and its context the parts.
func TestContextPartsAgy(t *testing.T) {
	t.Parallel()
	home, paneID := t.TempDir(), "w1:p1"
	logs := filepath.Join(home, "brain", statusLineSess, ".system_generated", "logs")
	if err := os.MkdirAll(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(logs, "transcript.jsonl")
	appendLog(t, logPath, `{"type":"USER_INPUT","source":"USER_EXPLICIT","status":"DONE","content":"hi"}
`)
	if err := os.MkdirAll(filepath.Join(home, "conversations"), 0o700); err != nil {
		t.Fatal(err)
	}
	conn, err := sql.Open("sqlite", filepath.Join(home, "conversations", statusLineSess+".db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	part := func(name string, tokens int, items ...[]byte) []byte {
		b := append(testPBBytes(1, []byte(name)), testPBVarint(4, tokens)...)
		for _, it := range items {
			b = append(b, testPBBytes(5, it)...)
		}
		return b
	}
	it := func(name string, tokens int) []byte {
		return append(testPBBytes(1, []byte(name)), testPBVarint(3, tokens)...)
	}
	if _, err := conn.Exec(`CREATE TABLE gen_metadata (idx INTEGER PRIMARY KEY, data BLOB)`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO gen_metadata VALUES (1, ?)`, encodeTestAgyMeter(1000, 512000,
		part("System Prompt", 100, it("identity", 30), it("guidelines", 70)), part("Hooks", 5), part("Skills", 200, it("skills", 200)),
		part("Tools", 95, it("read_file", 95)), part("Chat Messages", 600, it("0: USER_INPUT", 400), it("1: GENERIC", 200)))); err != nil {
		t.Fatal(err)
	}

	mock := &streamChatMockHerdr{kind: "agy", status: "idle", cwd: home, session: obj{"kind": "path", "value": logPath}}
	srv := &Server{home: home, dataDir: home, herdr: &Herdr{
		local:      &Machine{Name: "hub", Home: home, Local: true, Online: true, Agents: []string{"agy"}, conn: mock.conn()},
		remote:     map[string]*Machine{},
		names:      map[string]string{},
		named:      map[string]string{},
		runs:       map[string][2]string{},
		asks:       map[string]askCheck{},
		lastListOK: map[string]bool{"": true},
	}}
	if got, want := paneContextOf(t, srv, paneID), "messages=600 tools=95 system=100[guidelines:70 identity:30] skills=200 Hooks=5"; partsLine(got) != want || got.Used != 1000 || got.Window != 512000 || got.Estimated {
		t.Fatalf("context = %s (%+v)\nwant %s", partsLine(got), got, want)
	}

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/api/panes/"+paneID+"/chat", nil).WithContext(ctx)
	req.SetPathValue("id", paneID)
	rec, done := newSSETestRecorder(), make(chan struct{})
	go func() { defer close(done); srv.streamChat(rec, req) }()
	defer func() { cancel(); <-done }()
	for deadline := time.After(4 * time.Second); ; {
		for _, e := range rec.events() {
			if e.Event == "usage" {
				if e.Data["used"] != float64(1000) || e.Data["window"] != float64(512000) {
					t.Fatalf("usage = %v", e.Data)
				}
				return
			}
		}
		select {
		case <-rec.flushed:
		case <-deadline:
			t.Fatalf("no usage event; got %+v", rec.events())
		}
	}
}

func paneContextOf(t *testing.T, srv *Server, pane string) (out contextParts) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/panes/"+pane+"/context", nil)
	req.SetPathValue("id", pane)
	rec := httptest.NewRecorder()
	srv.paneContext(rec, req)
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != 200 {
		t.Fatalf("context: %d %s", rec.Code, rec.Body)
	}
	return out
}
