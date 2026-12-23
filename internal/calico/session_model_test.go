package calico

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A Claude Code goes on under another model on a new run of the same
// conversation: only at rest, alone in its workspace and with nothing typed,
// in the permission mode it was started in, and kept in history should the
// new run not start.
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
		{"a shell", func() {}, func() {}, r.shell, in, 409, "action_unavailable"},
		{"at work", func() { r.busy = true }, func() { r.busy = false }, r.mine, in, 409, "这一轮还没结束"},
		{"beside another terminal", func() { r.panes["w1:p2"] = [2]string{"w1", "t3"} }, func() { delete(r.panes, "w1:p2") }, r.mine, in, 409, "别的终端"},
		{"text typed there", func() { r.screen = inputBoxScreen("❯\u00a0半句话") }, func() { r.screen = inputBoxScreen("❯\u00a0") }, r.mine, in, 409, "半句话"},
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

	// On a dialog at its start, which registers nothing yet, whether herdr says so or not: the pane stays for the person
	// to answer it.
	var mine map[string]any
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

// A Codex on the shared daemon is told on it, naming only what changes.
func TestSetCodexModel(t *testing.T) {
	var got []string
	fakeCodexDaemon(t, func(method string, p map[string]any) any {
		if method == "thread/settings/update" {
			got = append(got, fmt.Sprint(p))
		}
		return map[string]any{}
	})
	s := &Server{home: t.TempDir()}
	for _, in := range [][2]string{{"gpt-x", "high"}, {"", "low"}} {
		if err := s.setCodexModel(context.Background(), "th1", in[0], in[1]); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"map[effort:high model:gpt-x threadId:th1]", "map[effort:low threadId:th1]"}; !slices.Equal(got, want) {
		t.Fatalf("told %q, want %q", got, want)
	}
}
