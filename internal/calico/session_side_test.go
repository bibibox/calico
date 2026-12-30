package calico

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bibibox/calico/web"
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
		if _, err := writeClaudeFork(p, chain, paneRigNative, newUUIDv4(), "分支"); err != nil {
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
	if o == nil || o.Session != paneRigNative || o.Side != "Why is that?" || o.Name != o.Side {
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
	own := map[string]any{"sid": s.bindings.m["w9:p1"].sid, "binding": s.bindings.m["w9:p1"].binding, "machine": "", "pane_id": "w9:p1", "workspace_id": "w9", "terminal_id": "t9"}
	say := func() string {
		t.Helper()
		r.mu.Lock()
		r.native = fork
		r.mu.Unlock()
		code, says, sent := r.do("prompt", own, map[string]any{"text": "again"})
		if code != 200 || len(sent) != 1 {
			t.Fatalf("a message to it: %d %q, sent %q", code, says, sent)
		}
		return sent[0]
	}
	if got := say(); got != "prompt w9:p1 "+sideChatRules+"again" { // its first never went in, as on a dialog at its start
		t.Fatalf("its first message went in as %q", got)
	}
	// It asks before each change for good: no other mode, not from its dialogs either.
	v := AgentView{PaneID: "w9:p1", Kind: "claude", IsAgent: true, Session: fork}
	if s.setPaneActions(&v, false); v.Actions.Model != modelReopen || v.Actions.Permissions != nil {
		t.Fatalf("its page can %+v", v.Actions)
	}
	r.mu.Lock()
	r.screen = strings.Replace(claudeDialog("rm x", "Remove it", ""), "   3. No", "   3. Yes, and switch to auto mode · auto mode handles these prompts for you\n   4. Yes, and switch to accept edits (auto-approve file edits and common file commands) for this session (shift+tab)\n   5. No", 1)
	r.mu.Unlock()
	a, err := s.dialogNow(t.Context(), "w9:p1", "claude")
	if err != nil || a == nil || len(a.Choices) != 3 || a.Choices[2].Text != "5" || a.Choices[2].Act != askRefuse {
		t.Fatalf("its dialog: %+v %v", a, err)
	}
	r.mu.Lock()
	r.screen = inputBoxScreen("❯\u00a0")
	r.mu.Unlock()
	if code, says, sent := r.do("model", own, map[string]any{"model": "opus", "permission": "auto"}); code != 400 || len(sent) != 0 {
		t.Fatalf("another mode: %d %q, sent %q", code, says, sent)
	}
	if code, says, sent := r.do("rename", own, map[string]any{"title": "新名字"}); code != 409 || !strings.Contains(says, "action_unavailable") || len(sent) != 0 {
		t.Fatalf("another name: %d %q, sent %q", code, says, sent)
	}
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	for _, m := range []map[string]any{
		{"type": "assistant", "uuid": "q0", "parentUuid": "u2", "message": map[string]any{"id": "m0", "role": "assistant", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": "No response requested."}}}}, // Claude Code's own, resuming a cut turn
		{"type": "user", "uuid": "q1", "parentUuid": "q0", "message": map[string]any{"role": "user", "content": sideChatRules + ask}},
		{"type": "assistant", "uuid": "q2", "parentUuid": "q1", "message": map[string]any{"id": "mq", "role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Because."}}}},
	} {
		line, _ := json.Marshal(m)
		f.Write(append(line, '\n'))
	}
	f.Close()
	if got := shown(); !slices.Equal(got, []string{"user " + ask, "assistant Because."}) {
		t.Fatalf("it shows %q", got)
	}
	if got := say(); got != "prompt w9:p1 again" {
		t.Fatalf("a later message went in as %q", got)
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

// Codex forks the thread as it stands, a turn under way too, in a side chat's own mode from the start: the daemon that has
// it loaded takes no such setting from the resume that follows.
func TestSideChatForksCodex(t *testing.T) {
	const fork = "0b6f3c2e-3333-4222-8333-777788889999"
	isolateForkOrigins(t)
	var got, named map[string]any
	_, _, mu := fakeCodexDaemon(t, func(method string, p map[string]any) any {
		if method == "thread/name/set" {
			named = p
		}
		if method != "thread/fork" {
			return map[string]any{}
		}
		got = p
		return map[string]any{"thread": map[string]any{"id": fork, "forkedFromId": actionsTestSession}}
	})
	home := t.TempDir()
	stubCodexBin(t, home)
	s := newBindingRig(t).s
	s.home = home
	src := &forkSrc{kind: "codex", session: actionsTestSession, cwd: home, status: "working"}
	want := map[string]any{"threadId": actionsTestSession, "cwd": home, "excludeTurns": true, "sandbox": "workspace-write", "approvalPolicy": "on-request", "approvalsReviewer": "auto_review"}
	for _, native := range []bool{false, true} {
		if native {
			s.native.ctx = t.Context()
			want["config"] = map[string]any{"tools.update_plan.enabled": true}
			want["developerInstructions"] = strings.TrimSpace(codexPlanPrompt)
		}
		id, o, err := s.forkSession(t.Context(), src, nil, "问题", "问题")
		mu.Lock()
		params, name := got, named
		mu.Unlock()
		if err != nil || id != fork || !reflect.DeepEqual(params, want) {
			t.Fatalf("forked %q %v with %v, want %v", id, err, params, want)
		}
		if o.Side != "问题" || name["threadId"] != fork || name["name"] != "问题" {
			t.Fatalf("named %v, from %+v", name, o)
		}
	}
	if args := strings.Join(sideChatArgs("codex"), " "); args != "--sandbox workspace-write --ask-for-approval on-request -c approvals_reviewer=auto_review" {
		t.Fatalf("resumed with %s", args)
	}
}

// Side chats fill no place of the sessions history lists.
func TestSideChatsKeepOutOfHistoryCap(t *testing.T) {
	historyForTest(t)
	s := newTestAPIHub(t, "hub").srv
	s.remember(&Ended{Kind: "claude", Session: "mine"})
	for i := range maxEnded + 5 {
		id := fmt.Sprintf("side-%d", i)
		s.recordForkOrigin("claude", id, "", &ForkOrigin{Kind: "claude", Session: "mine", Side: "?", At: time.Unix(int64(i), 0)})
		s.remember(&Ended{Kind: "claude", Session: id})
	}
	n := 0
	for _, e := range s.endedSessions() {
		if e.Session == "mine" {
			n++
		}
	}
	if n != 1 || len(s.endedSessions()) != maxEnded+1 {
		t.Fatalf("%d of %d entries is the listed session", n, len(s.endedSessions()))
	}

	// Nor of the forks whose source is remembered, or the other way round.
	s.recordForkOrigin("claude", "fork", "", &ForkOrigin{Kind: "claude", Session: "mine"})
	for i := range maxForkOrigins + 5 {
		s.recordForkOrigin("claude", fmt.Sprintf("later-%d", i), "", &ForkOrigin{Kind: "claude", Session: "mine", Side: "?", At: time.Unix(int64(1000+i), 0)})
	}
	if s.forkOriginOf("claude", "fork") == nil || s.forkOriginOf("claude", "side-0") != nil {
		t.Fatal("side chats and other forks share a cap")
	}
}

// Side chats and split sessions embed the app through the Hub's normal routes.
func TestSideChatPageFrames(t *testing.T) {
	s := &Server{token: "tok", home: t.TempDir(), web: web.FS}
	h := s.Routes()
	for url, want := range map[string]string{
		"/":                  "DENY",
		"/?side=1":           "SAMEORIGIN",
		"/?split=1":          "SAMEORIGIN",
		"/?side=0":           "DENY",
		"/?split=0":          "DENY",
		"/api/state?side=1":  "DENY",
		"/api/state?split=1": "DENY",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, url, nil))
		if want == "SAMEORIGIN" && (rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html")) {
			t.Errorf("%s: expected app HTML, got %d %q", url, rec.Code, rec.Header().Get("Content-Type"))
		}
		if got := rec.Header().Get("X-Frame-Options"); got != want {
			t.Errorf("%s: %q, want %q", url, got, want)
		}
	}
}

// A side chat loses the answers that would take it out of asking, and no others.
func TestLeavesAsking(t *testing.T) {
	for label, want := range map[string]bool{
		"Yes, and switch to auto mode · auto mode handles these prompts for you":                                          true,
		"Yes, and switch to accept edits (auto-approve file edits and common file commands) for this session (shift+tab)": true,
		"Yes, and accept edits for this session":                                                                          true,
		"Yes, and switch to auto (no routine prompts; Claude judges) for this session":                                    true,
		"Yes, and switch to BYPASS PERMISSIONS (no further prompts) for this session":                                     true,
		"Yes, and always allow access to tmp/ from this project and switch to accept edits (auto-approve file edits)":     true,
		"Yes, and use auto mode":                              true,
		"Yes, auto-accept edits":                              true,
		"Yes, and bypass permissions":                         true,
		"Yes, clear context (42% used) and auto-accept edits": true,
		"Yes":                                false,
		"Yes, manually approve edits":        false,
		"Yes, and don't ask again for: ls *": false,
		"Yes, and always allow access to /w from this project": false,
		"Yes, use the existing helper":                         false,
		"Yes, switch to Postgres (Recommended)":                false,
		"Yes, accept the change":                               false,
	} {
		if leavesAskingRe.MatchString(label) != want {
			t.Errorf("%q: want %v", label, want)
		}
	}
}
