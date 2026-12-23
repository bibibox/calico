package calico

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// sideLog writes Claude Code log lines, each "uuid parent block": block a
// text, call:<id>, result:<id> (of the parent's call) or think. Calls of one
// letter share a response.
func sideLog(t *testing.T, dir, session string, lines ...string) string {
	t.Helper()
	var b strings.Builder
	for _, l := range lines {
		f := strings.SplitN(l, " ", 3)
		id, parent, block := f[0], any(f[1]), f[2]
		if f[1] == "-" {
			parent = nil
		}
		m := map[string]any{"type": "assistant", "uuid": id, "parentUuid": parent, "sessionId": session, "cwd": dir}
		content := map[string]any{"type": "text", "text": block}
		kind, arg, _ := strings.Cut(block, ":")
		switch {
		case strings.HasPrefix(id, "u"):
			m["type"] = "user"
			m["message"] = map[string]any{"role": "user", "content": block}
		case kind == "call":
			content = map[string]any{"type": "tool_use", "id": arg, "name": "Bash", "input": map[string]any{"command": "true"}}
		case kind == "think":
			content = map[string]any{"type": "thinking", "thinking": "hm"}
		case kind == "result":
			m["type"], m["sourceToolAssistantUUID"] = "user", parent
			m["message"] = map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": arg, "content": "ok"}}}
		}
		if m["message"] == nil {
			m["message"] = map[string]any{"id": "m" + id[:1], "role": "assistant", "content": []any{content}}
		}
		line, _ := json.Marshal(m)
		b.Write(append(line, '\n'))
	}
	p := filepath.Join(dir, session+".jsonl")
	os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// A side chat gets the conversation as it stands: of a turn under way, what is
// done, and nothing a tool has yet to answer.
func TestClaudeForkTip(t *testing.T) {
	head := []string{"u1 - hi", "a1 u1 hello", "u2 a1 go"}
	for _, c := range []struct {
		why  string
		then []string
		want string
	}{
		{"at rest", []string{"b1 u2 done"}, "u1 a1 u2 b1"},
		{"nothing back yet", nil, "u1 a1 u2"},
		{"a call waits", []string{"b1 u2 call:t1"}, "u1 a1 u2"},
		{"a step done, the next waits", []string{"b1 u2 call:t1", "r1 b1 result:t1", "c1 r1 call:t2"}, "u1 a1 u2 b1 r1"},
		{"two at once, one done", []string{"b1 u2 call:t1", "b2 b1 call:t2", "r1 b1 result:t1"}, "u1 a1 u2 b1 r1"},
		{"thinking so far", []string{"b1 u2 call:t1", "r1 b1 result:t1", "c1 r1 think"}, "u1 a1 u2 b1 r1"},
	} {
		p := sideLog(t, t.TempDir(), paneRigNative, append(slices.Clone(head), c.then...)...)
		chain, err := claudeForkTip(p)
		if err != nil {
			t.Fatalf("%s: %v", c.why, err)
		}
		if got := strings.Join(forkChainUUIDs(t, p, chain), " "); got != c.want {
			t.Errorf("%s: kept %q, want %q", c.why, got, c.want)
		}
		if _, err := writeClaudeFork(p, chain, paneRigNative, newUUIDv4()); err != nil {
			t.Errorf("%s: %v", c.why, err)
		}
	}
}

// Asked beside a Claude Code at work, a side chat opens on a fork of its own
// with the question under the rules, asking before each change whatever mode
// its source runs in; the source is left alone. It shows from its question on,
// belongs to its source, and is in no list of sessions.
func TestSideChat(t *testing.T) {
	historyForTest(t)
	r := newPaneRig(t)
	s := r.h.srv
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(r.h.dir, ".claude"))
	stubAgentBin(t, r.h.dir, "claude")
	shortForkChecks(t)
	projects, sessions := filepath.Join(r.h.dir, ".claude", "projects", "p"), filepath.Join(r.h.dir, ".claude", "sessions")
	os.MkdirAll(sessions, 0o755)
	sideLog(t, projects, paneRigNative, "u1 - hi", "a1 u1 hello", "u2 a1 go", "b1 u2 call:t1")
	s.herdr.RememberPerm("w1:p1", "bypassPermissions")
	s.herdr.RememberRun("w1:p1", "opus", "high")
	fork := ""
	r.mu.Lock()
	r.cwd, r.busy, r.screen = r.h.dir, true, inputBoxScreen("❯\u00a0")
	r.onRun = func(starts bool) {
		logs, _ := filepath.Glob(filepath.Join(projects, "*.jsonl"))
		for _, p := range logs {
			if id := claudeSessionID(p); starts && id != paneRigNative {
				fork = id
				b, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "sessionId": id})
				os.WriteFile(filepath.Join(sessions, "1.json"), b, 0o600)
			}
		}
	}
	r.mu.Unlock()

	if code, says, sent := r.do("side", r.mine, map[string]any{"text": " \n"}); code != 400 || len(sent) != 0 {
		t.Fatalf("no question: %d %q, sent %q", code, says, sent)
	}
	ask := "> go\n\nWhy is that?"
	code, says, sent := r.do("side", r.mine, map[string]any{"text": ask})
	if code != 200 || len(sent) != 2 || fork == "" {
		t.Fatalf("side chat: %d %q, fork %q, sent %q", code, says, fork, sent)
	}
	if want := "start w9:p1 [--model opus --effort high --permission-mode default --resume " + fork; !strings.HasPrefix(sent[0], want) {
		t.Fatalf("started %q, want %q first", sent[0], want)
	}
	if want := "prompt w9:p1 " + sideChatRules + ask; sent[1] != want {
		t.Fatalf("asked %q, want %q", sent[1], want)
	}
	o := s.sideChatOrigin("claude", fork, "")
	if o == nil || o.Session != paneRigNative || o.Side != "Why is that?" {
		t.Fatalf("its source: %+v", o)
	}

	// Its log, before the question is in it and after.
	path := filepath.Join(projects, fork+".jsonl")
	shown := func() (out []string) {
		tr := newTranscript(path, "claude")
		tr.openView()
		for _, m := range tr.msgs {
			out = append(out, m.Kind+" "+m.Text)
		}
		return out
	}
	if got := shown(); len(got) != 0 {
		t.Fatalf("before its question it shows %q", got)
	}
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	for _, m := range []map[string]any{
		{"type": "user", "uuid": "q1", "parentUuid": "u2", "message": map[string]any{"role": "user", "content": sideChatRules + ask}},
		{"type": "assistant", "uuid": "q2", "parentUuid": "q1", "message": map[string]any{"id": "mq", "role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Because."}}}},
	} {
		line, _ := json.Marshal(m)
		f.Write(append(line, '\n'))
	}
	f.Close()
	if got := shown(); !slices.Equal(got, []string{"user " + ask, "assistant Because."}) {
		t.Fatalf("it shows %q", got)
	}

	// Ended, history tells the page whose it is; no list of personal sessions has it.
	s.remember(&Ended{ID: "h1", Kind: "claude", Session: fork, Cwd: r.h.dir, CalicoBorn: true})
	views := s.endedViews(s.endedSessions())
	if len(views) != 1 || views[0].ForkedFrom != o {
		t.Fatalf("history: %+v", views)
	}
	if rows := s.personalRows([]AgentView{{PaneID: "w9:p1", Kind: "claude", Session: fork, IsAgent: true, Duty: "on"}}, nil, s.endedSessions()); len(rows) != 0 {
		t.Fatalf("listed as a session: %+v", rows)
	}
}

// Only a side chat's page may be framed, and only by Calico's own.
func TestSideChatPageFrames(t *testing.T) {
	h := securityHeaders(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	for url, want := range map[string]string{"/": "DENY", "/?side=1": "SAMEORIGIN", "/?side=0": "DENY", "/api/state?side=1": "DENY"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, url, nil))
		if got := rec.Header().Get("X-Frame-Options"); got != want {
			t.Errorf("%s: %q, want %q", url, got, want)
		}
	}
}
