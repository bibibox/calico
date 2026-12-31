package calico

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// A Claude Code goes on under another model on a new run of the same
// conversation: only at rest, alone in its workspace and with nothing typed,
// in the permission mode it was started in unless given another, and kept in
// history should the new run not start.
func TestModelCommandReopensClaude(t *testing.T) {
	historyForTest(t)
	r := newPaneRig(t)
	s := r.h.srv
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(r.h.dir, ".claude"))
	stubAgentBin(t, r.h.dir, "claude")
	log := filepath.Join(r.h.dir, ".claude", "projects", "p", paneRigNative+".jsonl")
	os.MkdirAll(filepath.Dir(log), 0o755)
	os.WriteFile(log, []byte(fmt.Sprintf(`{"type":"user","uuid":"u1","sessionId":%q,"cwd":%q,"message":{"role":"user","content":"hi"}}`+"\n", paneRigNative, r.h.dir)), 0o600)
	s.herdr.RememberPerm("w1:p1", "plan")
	r.mu.Lock()
	r.cwd, r.screen = r.h.dir, inputBoxScreen("❯\u00a0")
	r.mu.Unlock()
	// What a started Claude Code leaves: the registration of its process, here this test's own.
	reg := filepath.Join(r.h.dir, ".claude", "sessions", "1.json")
	os.MkdirAll(filepath.Dir(reg), 0o755)
	runs := func(session string) {
		os.Remove(reg)
		if session != "" {
			os.WriteFile(reg, []byte(fmt.Sprintf(`{"pid":%d,"sessionId":%q}`, os.Getpid(), session)), 0o600)
		}
	}
	shortForkChecks(t)
	set := func(f func()) { r.mu.Lock(); defer r.mu.Unlock(); f() }
	set(func() { r.onRun = func(starts bool) { runs(map[bool]string{true: paneRigNative}[starts]) } })
	in := map[string]any{"model": "opus", "effort": "high"}
	kept := func() *Ended {
		i := slices.IndexFunc(s.endedSessions(), func(e *Ended) bool { return e.Session == paneRigNative })
		if i < 0 {
			return nil
		}
		return s.endedSessions()[i]
	}

	for _, c := range []struct {
		why     string
		on, off func()
		target  map[string]any
		in      map[string]any
		code    int
		says    string
	}{
		{"a flag for a model", func() {}, func() {}, r.mine, map[string]any{"model": "--x"}, 400, "bad_command"},
		{"a mode it has not", func() {}, func() {}, r.mine, map[string]any{"permission": "full-access"}, 400, "bad_command"},
		{"a shell", func() {}, func() {}, r.shell, in, 409, "action_unavailable"},
		{"at work", func() { r.busy = true }, func() { r.busy = false }, r.mine, in, 409, "这一轮还没结束"},
		{"beside another terminal", func() { r.panes["w1:p2"] = [2]string{"w1", "t3"} }, func() { delete(r.panes, "w1:p2") }, r.mine, in, 409, "别的终端"},
		{"text typed there", func() { r.screen = inputBoxScreen("❯\u00a0半句话") }, func() { r.screen = inputBoxScreen("❯\u00a0") }, r.mine, in, 409, "半句话"},
		{"a shell command begun", func() { r.screen = inputBoxScreen("!\u00a0echo build") }, func() { r.screen = inputBoxScreen("❯\u00a0") }, r.mine, in, 409, "! echo build"},
		{"on a panel", func() { r.screen = claudeConfigPanel }, func() { r.screen = inputBoxScreen("❯\u00a0") }, r.mine, in, 409, "没有停在输入框"},
	} {
		set(c.on)
		code, says, sent := r.do("model", c.target, c.in)
		set(c.off)
		if code != c.code || !strings.Contains(says, c.says) || len(sent) != 0 || kept() != nil {
			t.Fatalf("%s: %d %q, sent %q, kept %+v", c.why, code, says, sent, kept())
		}
	}

	code, says, sent := r.do("model", r.mine, in)
	if code != 200 || len(sent) != 2 || sent[0] != "close w1" {
		t.Fatalf("reopened: %d %q, sent %q", code, says, sent)
	}
	if want := "--model opus --effort high --permission-mode plan --resume " + paneRigNative; !strings.HasPrefix(sent[1], "start w9:p1 ["+want) {
		t.Fatalf("started %q, want %q first", sent[1], want)
	}
	if run, _ := s.herdr.Run("w9:p1"); run == nil || *run != [2]string{"opus", "high"} || s.herdr.Perm("w9:p1") != "plan" || !s.herdr.Born("w9:p1") {
		t.Fatalf("the new run: %v, perm %q, born %v", run, s.herdr.Perm("w9:p1"), s.herdr.Born("w9:p1"))
	}
	if b := s.bindings.m["w9:p1"]; b == nil || b.sid != r.sid {
		t.Fatalf("the new pane is on %+v, want session %s", b, r.sid)
	}
	if e := kept(); e == nil || e.Reason != "model" || !e.CalicoBorn {
		t.Fatalf("until a list shows it running, history has %+v", e)
	}

	// It runs in w1:p1 again. A start that fails, or a Claude Code gone at once: the pane it made goes too, and history
	// has the session to go on from.
	runAgain := func() map[string]any {
		t.Helper()
		if b := s.bindings.m["w9:p1"]; b != nil {
			s.detachSession("w9:p1", r.sid, b.binding)
		}
		set(func() { delete(r.panes, "w9:p1"); r.panes["w1:p1"], r.claude = [2]string{"w1", "t1"}, "w1:p1" })
		binding, err := s.attachSession("w1:p1", "mine", r.sid, 0)
		if err != nil {
			t.Fatal(err)
		}
		s.herdr.SetBorn("w1:p1", true)
		s.herdr.RememberRun("w1:p1", "opus", "high")
		return with(r.mine, "binding", binding)
	}
	for _, c := range []struct {
		why  string
		on   func()
		code int
		says string
	}{
		{"a start that fails", func() { r.startErr = &HerdrError{Code: "agent_name_taken", Message: "no start"} }, 409, "no start"},
		{"gone at once", func() { r.startErr, r.exited, r.onRun = nil, true, func(bool) { runs("") } }, 409, "没能确认"},
	} {
		mine := runAgain()
		set(c.on)
		code, body := postSessionCommand(r.h, "model", mine, map[string]any{"model": "sonnet"})
		e := kept()
		if msg, _ := body["error"].(string); code != c.code || !strings.Contains(msg, c.says) || e == nil || body["history_id"] != e.ID || e.Model != "opus" {
			t.Fatalf("%s: %d %v, kept %+v", c.why, code, body, e)
		}
		set(func() {
			if len(r.panes) != 1 {
				t.Errorf("%s: panes left open: %v", c.why, r.panes)
			}
		})
		if pane, _ := s.sessionWriter(r.sid, ""); pane != "" {
			t.Fatalf("%s: %s still holds the session", c.why, pane)
		}
	}

	// Another permission mode, all else as it was.
	mine := runAgain()
	set(func() {
		r.startErr, r.exited, r.onRun = nil, false, func(starts bool) { runs(map[bool]string{true: paneRigNative}[starts]) }
	})
	code, says, sent = r.do("model", mine, map[string]any{"model": "opus", "effort": "high", "permission": "auto"})
	if want := "start w9:p1 [--model opus --effort high --permission-mode auto --resume "; code != 200 || len(sent) != 2 || !strings.HasPrefix(sent[1], want) || s.herdr.Perm("w9:p1") != "auto" {
		t.Fatalf("another mode: %d %q, sent %q, recorded %q", code, says, sent, s.herdr.Perm("w9:p1"))
	}
	set(func() { r.onRun = func(bool) { runs("") } })

	// On a dialog at its start, which registers nothing yet, whether herdr says so or not: the pane stays for the person
	// to answer it.
	for _, says := range []*HerdrError{{Code: "agent_not_ready", Message: "asks"}, nil} {
		mine = runAgain()
		set(func() { r.startErr, r.exited = says, false })
		code, body := postSessionCommand(r.h, "model", mine, map[string]any{"model": "sonnet"})
		set(func() {
			if _, open := r.panes["w9:p1"]; code != 202 || body["pane_id"] != "w9:p1" || body["warning"] == nil || !open {
				t.Fatalf("on a dialog (%v): %d %v, panes %v", says, code, body, r.panes)
			}
		})
	}

	// Its old process still there: nothing starts beside it.
	mine = runAgain()
	set(func() { r.onRun = nil })
	runs(paneRigNative)
	wait := runGoneWait
	runGoneWait = 0
	t.Cleanup(func() { runGoneWait = wait })
	code, says, sent = r.do("model", mine, in)
	if code != 409 || !strings.Contains(says, "还没退出") || !slices.Equal(sent, []string{"close w1"}) || kept() == nil {
		t.Fatalf("its process lingers: %d %q, sent %q, kept %+v", code, says, sent, kept())
	}
}

// A Codex on the shared daemon is told on it, naming only what changes; a writable workspace is the one its settings make.
func TestSetCodexRun(t *testing.T) {
	var got []string
	fakeCodexDaemon(t, func(method string, p map[string]any) any {
		if method == "thread/settings/update" {
			got = append(got, fmt.Sprint(p))
		}
		if method == "config/read" {
			return map[string]any{"config": map[string]any{"sandbox_workspace_write": map[string]any{"network_access": true, "writable_roots": []string{p["cwd"].(string) + "/x"}}}}
		}
		return map[string]any{}
	})
	s := &Server{home: t.TempDir()}
	for _, in := range [][3]string{{"gpt-x", "high"}, {"", "low"}, {"", "", "read-only"}, {"", "", "auto"}, {"", "", "auto-review"}, {"", "", "full-access"}} {
		if err := s.setCodexRun(context.Background(), &forkSrc{session: "th1", cwd: "/w"}, in[0], in[1], in[2]); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"map[effort:high model:gpt-x threadId:th1]", "map[effort:low threadId:th1]",
		"map[approvalPolicy:on-request approvalsReviewer:user sandboxPolicy:map[type:readOnly] threadId:th1]",
		"map[approvalPolicy:on-request approvalsReviewer:user sandboxPolicy:map[excludeSlashTmp:false excludeTmpdirEnvVar:false networkAccess:true type:workspaceWrite writableRoots:[/w/x]] threadId:th1]",
		"map[approvalPolicy:on-request approvalsReviewer:auto_review sandboxPolicy:map[excludeSlashTmp:false excludeTmpdirEnvVar:false networkAccess:true type:workspaceWrite writableRoots:[/w/x]] threadId:th1]",
		"map[approvalPolicy:never sandboxPolicy:map[type:dangerFullAccess] threadId:th1]"}; !slices.Equal(got, want) {
		t.Fatalf("told %q, want %q", got, want)
	}
}

// The page's command does so for the Codex in its pane, and what it is told is what the pane runs with from then on.
func TestModelCommandTellsCodex(t *testing.T) {
	var got map[string]any
	fakeCodexDaemon(t, func(method string, p map[string]any) any {
		if method == "thread/settings/update" {
			got = p
		}
		return map[string]any{}
	})
	r := newPaneRig(t)
	s := r.h.srv
	log := filepath.Join(os.Getenv("CODEX_HOME"), "sessions", "2026", "01", "01", "rollout-2026-01-01T00-00-00-"+actionsTestSession+".jsonl")
	os.MkdirAll(filepath.Dir(log), 0o755)
	os.WriteFile(log, []byte(fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"cwd":%q}}`+"\n", actionsTestSession, r.h.dir)), 0o600)
	r.mu.Lock()
	r.kind, r.native, r.cwd, r.busy = "codex", actionsTestSession, r.h.dir, true
	r.mu.Unlock()
	title := func(p codexTitlePane) {
		s.codexTitleMu.Lock()
		s.codexTitles = map[string]*codexTitlePane{"w1:p1": &p}
		s.codexTitleMu.Unlock()
	}
	title(codexTitlePane{daemon: true, prefix: actionsTestSession[:29]})
	if s.onCodexDaemon("w1:p1", actionsTestSession) {
		t.Fatal("a title's clipped id names a session for sure")
	}
	s.rememberPaneSession("w1:p1", "codex", actionsTestSession)
	if !s.onCodexDaemon("w1:p1", actionsTestSession) || s.onCodexDaemon("w1:p1", paneRigNative) {
		t.Fatal("reopened on the daemon, not known to be till its title is confirmed")
	}
	if title(codexTitlePane{prefix: actionsTestSession[:29]}); s.onCodexDaemon("w1:p1", actionsTestSession) {
		t.Fatal("one that runs on its own, titled so by its user's settings, taken for one on the daemon")
	}
	title(codexTitlePane{id: actionsTestSession, path: log})
	s.herdr.RememberRun("w1:p1", "gpt-x", "high")
	w := httptest.NewRecorder()
	s.changeModel(w, httptest.NewRequest("POST", "/", nil), commandTarget{PaneID: "w1:p1"}, []byte(`{"permission":"read-only"}`))
	want := map[string]any{"threadId": actionsTestSession, "approvalPolicy": "on-request", "approvalsReviewer": "user", "sandboxPolicy": map[string]any{"type": "readOnly"}}
	if w.Code != 200 || !reflect.DeepEqual(got, want) || s.herdr.Perm("w1:p1") != "read-only" {
		t.Fatalf("%d %s, told %v, recorded %q", w.Code, w.Body, got, s.herdr.Perm("w1:p1"))
	}
	if run, _ := s.herdr.Run("w1:p1"); run == nil || *run != [2]string{"gpt-x", "high"} {
		t.Fatalf("its run: %v", run)
	}
}
