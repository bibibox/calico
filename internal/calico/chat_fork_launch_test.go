package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func shortForkChecks(t *testing.T) {
	t.Helper()
	wait, every := forkCheckWait, forkCheckEvery
	forkCheckWait, forkCheckEvery = 300*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { forkCheckWait, forkCheckEvery = wait, every })
}

func stubCodexBin(t *testing.T, dir string) { stubAgentBin(t, dir, "codex") }

func stubAgentBin(t *testing.T, dir, kind string) {
	t.Helper()
	prev, had := binCache.Load(kind)
	binCache.Store(kind, writeExecutable(t, dir, kind, "#!/bin/sh\nexit 0\n"))
	t.Cleanup(func() {
		if had {
			binCache.Store(kind, prev)
		} else {
			binCache.Delete(kind)
		}
	})
}

// holdCodexLock holds thread id's writer lock as another Codex client does,
// until the returned func lets go.
func holdCodexLock(t *testing.T, id string) func() {
	t.Helper()
	dir := filepath.Join(os.Getenv("CODEX_HOME"), "thread-writer-locks")
	os.MkdirAll(dir, 0o700)
	f, err := os.Create(filepath.Join(dir, id+".lock"))
	if err == nil {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	}
	if err != nil {
		t.Fatal(err)
	}
	return func() { f.Close() }
}

// Codex forks in the shared daemon when it answers, and only there once asked:
// a request that went out and failed is never made again in a stdio server.
// Without a daemon the stdio app-server forks as before.
func TestCallCodexForkPrefersDaemonAndNeverForksTwice(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "stdio-ran")
	t.Setenv("FORK_MARK", mark)
	bin := writeExecutable(t, t.TempDir(), "codex", `#!/bin/sh
printf x >> "$FORK_MARK"
while IFS= read -r line; do
  case "$line" in
    *'"id":1'*) echo '{"id":1,"result":{}}' ;;
    *'"id":2'*) echo '{"id":2,"result":{"thread":{"id":"from-stdio"}}}' ;;
  esac
done
`)
	s := &Server{home: t.TempDir()}
	params := map[string]any{"threadId": "src", "beforeTurnId": "t2", "excludeTurns": true}
	stdioRan := func() bool { _, err := os.Stat(mark); return err == nil }

	var got map[string]any
	_, _, gmu := fakeCodexDaemon(t, func(method string, p map[string]any) any {
		if method == "thread/fork" {
			got = p
			return map[string]any{"thread": map[string]any{"id": "from-daemon"}}
		}
		return map[string]any{}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, err := s.callCodexFork(ctx, bin, params)
	gmu.Lock()
	before, thread := got["beforeTurnId"], got["threadId"]
	gmu.Unlock()
	if err != nil || !strings.Contains(string(raw), "from-daemon") || before != "t2" || thread != "src" || stdioRan() {
		t.Fatalf("daemon fork: %s %v, params %v %v, stdio ran %v", raw, err, before, thread, stdioRan())
	}

	release := make(chan struct{})
	_, calls, _ := fakeCodexDaemon(t, func(method string, _ map[string]any) any {
		if method == "thread/fork" {
			<-release // sent, never answered in time
		}
		return map[string]any{}
	})
	go func() { time.Sleep(400 * time.Millisecond); close(release) }()
	sctx, scancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer scancel()
	if raw, err := s.callCodexFork(sctx, bin, params); err == nil || stdioRan() {
		t.Fatalf("a fork the daemon took but didn't answer: %s %v, stdio ran %v", raw, err, stdioRan())
	}
	if !slices.Contains(calls(), "thread/fork") {
		t.Fatalf("daemon calls %v", calls())
	}

	t.Setenv("CODEX_HOME", t.TempDir()) // no daemon here
	if raw, err := s.callCodexFork(ctx, bin, params); err != nil || !strings.Contains(string(raw), "from-stdio") || !stdioRan() {
		t.Fatalf("no daemon: %s %v, stdio ran %v", raw, err, stdioRan())
	}
}

// A Claude Code fork counts once the pane's own process is registered with
// the forked session: not with a copy, and not while another live process
// holds the same session.
func TestForkLaunchCheckClaudeByRegistration(t *testing.T) {
	shortForkChecks(t)
	const fork, other = "22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333"
	home := t.TempDir()
	cfg := filepath.Join(home, ".claude")
	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	os.MkdirAll(filepath.Join(cfg, "sessions"), 0o700)
	reg := func(pid int, session string) {
		b, _ := json.Marshal(map[string]any{"pid": pid, "sessionId": session})
		if err := os.WriteFile(filepath.Join(cfg, "sessions", strconv.Itoa(pid)+".json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mine, elsewhere := os.Getpid(), holdOpen(t)
	sock := filepath.Join(home, "herdr.sock")
	startFakeHerdrSocket(t, sock, func(method string, _ map[string]any) (any, *HerdrError, bool) {
		switch method {
		case "agent.get":
			return map[string]any{"agent": map[string]any{"agent": "claude", "agent_status": "idle"}}, nil, false
		case "pane.process_info":
			return map[string]any{"process_info": map[string]any{"pane_id": "w1:p1",
				"foreground_processes": []map[string]any{{"pid": mine, "name": "claude", "argv": []string{"claude", "--resume", fork}}}}}, nil, false
		}
		return map[string]any{}, nil, false
	})
	s := &Server{herdr: newHerdr(sock, "local", home), home: home}
	check := func() error { return s.forkLaunchCheck(context.Background(), "claude", "w1:p1", fork) }

	if err := check(); !errors.Is(err, errForkUnsure) {
		t.Fatalf("not registered yet: %v", err)
	}
	reg(mine, other)
	if err := check(); !errors.Is(err, errForkOther) {
		t.Fatalf("resumed into a copy: %v", err)
	}
	reg(mine, fork)
	if err := check(); err != nil {
		t.Fatalf("its own session: %v", err)
	}
	reg(elsewhere, fork)
	if err := check(); !errors.Is(err, errForkHeld) {
		t.Fatalf("another process has it too: %v", err)
	}
}

// Continuing a kept branch from history reopens it as Calico's, then holds off
// until the pane is seen on the forked thread in the daemon, on a dialog too:
// held elsewhere or on another thread, the pane closes, nothing is typed, and
// the entry stays with its id and draft even when a poll forgot it meanwhile.
func TestContinueForkBranchChecksBeforeAnything(t *testing.T) {
	shortForkChecks(t)
	const fork = "0b6f3c2e-3333-4222-8333-777788889999"
	var loaded []string
	_, _, dmu := fakeCodexDaemon(t, func(method string, _ map[string]any) any {
		if method == "thread/loaded/list" {
			return map[string]any{"data": loaded}
		}
		return map[string]any{}
	})
	home := t.TempDir()
	stubCodexBin(t, home)
	branch := &Ended{ID: "h1", Kind: "codex", Session: fork, Cwd: home, CalicoBorn: true, Reason: "fork", Draft: "接着问"}
	history.Lock()
	orig, origLoaded := history.list, history.loaded
	history.list, history.loaded = []*Ended{branch}, true
	history.Unlock()
	forkOrigins.Lock()
	origBy, origPane, origFL := forkOrigins.bySession, forkOrigins.byPane, forkOrigins.loaded
	forkOrigins.bySession = map[string]*ForkOrigin{"codex:" + fork: {Kind: "codex", Session: "src"}}
	forkOrigins.byPane, forkOrigins.loaded = map[string]pendingFork{}, true
	forkOrigins.Unlock()
	t.Cleanup(func() {
		history.Lock()
		history.list, history.loaded = orig, origLoaded
		history.Unlock()
		forkOrigins.Lock()
		forkOrigins.bySession, forkOrigins.byPane, forkOrigins.loaded = origBy, origPane, origFL
		forkOrigins.Unlock()
	})

	var mu sync.Mutex
	var closed, prompts []string
	title, screen, forget, dialog := "", "", false, false
	sock := filepath.Join(home, "herdr.sock")
	startFakeHerdrSocket(t, sock, func(method string, p map[string]any) (any, *HerdrError, bool) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "workspace.create":
			return map[string]any{"workspace": map[string]any{"workspace_id": "w1"}, "root_pane": map[string]any{"pane_id": "w1:p1"}}, nil, false
		case "agent.start":
			if dialog {
				return nil, &HerdrError{Code: "agent_not_ready", Message: "codex blocked on startup"}, false
			}
		case "agent.get":
			return map[string]any{"agent": map[string]any{"agent": "codex", "agent_status": "idle", "terminal_title_stripped": title}}, nil, false
		case "pane.read":
			if forget { // meanwhile a poll listing the pane forgot its history entry (observeEndings)
				history.Lock()
				history.list = slices.DeleteFunc(history.list, func(e *Ended) bool { return e.Session == fork })
				history.Unlock()
			}
			return map[string]any{"read": map[string]any{"text": screen}}, nil, false
		case "workspace.close":
			closed = append(closed, p["workspace_id"].(string))
		case "agent.prompt":
			prompts = append(prompts, p["text"].(string))
		}
		return map[string]any{}, nil, false
	})
	s := &Server{herdr: newHerdr(sock, "local", home), home: home, dataDir: filepath.Join(home, ".calico")}
	launch := func(ttl, scr string, live []string, drop, onDialog bool) (int, map[string]any) {
		t.Helper()
		mu.Lock()
		title, screen, forget, dialog, closed, prompts = ttl, scr, drop, onDialog, nil, nil
		mu.Unlock()
		dmu.Lock()
		loaded = live
		dmu.Unlock()
		// Asked early, a fork's branch still answers plainly, once checked.
		body, _ := json.Marshal(map[string]any{"kind": "codex", "cwd": home, "args": resumeArgs("codex", fork), "prompt": "继续", "early": true})
		rec := httptest.NewRecorder()
		s.launchAgent(rec, httptest.NewRequest(http.MethodPost, "/api/agents", bytes.NewReader(body)))
		var res map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &res)
		return rec.Code, res
	}
	kept := func() *Ended {
		for _, e := range s.endedSessions() {
			if e.Session == fork {
				return e
			}
		}
		return nil
	}
	idle := inputBoxScreen("› ")

	for _, tc := range []struct {
		name, title, screen, why string
		forget, dialog           bool
	}{
		{"held by another client, its lock screen taken for a dialog", "", "■ This conversation is open in another app.\n", "别的客户端", true, true},
		{"on another thread", "proj | 11111111-1111-4111-8111-111111111111", idle, "不是分叉出的会话", false, false},
		{"on a dialog, never seen on it", "", idle, "没能确认", false, true},
	} {
		code, res := launch(tc.title, tc.screen, []string{fork}, tc.forget, tc.dialog)
		mu.Lock()
		gotClosed, gotPrompts := slices.Clone(closed), slices.Clone(prompts)
		mu.Unlock()
		msg, _ := res["error"].(string)
		if code != 409 || res["code"] != "fork_unwritable" || res["history_id"] != "h1" || !strings.Contains(msg, tc.why) || !strings.Contains(msg, "历史记录") {
			t.Fatalf("%s: %d %v", tc.name, code, res)
		}
		if !slices.Equal(gotClosed, []string{"w1"}) || len(gotPrompts) != 0 {
			t.Fatalf("%s: closed %v, typed %q", tc.name, gotClosed, gotPrompts)
		}
		if e := kept(); e == nil || e.ID != "h1" || e.Draft != "接着问" || e.Reason != "fork" || !e.CalicoBorn {
			t.Fatalf("%s: kept %+v", tc.name, e)
		}
	}

	// On the forked thread, which the daemon runs: it opens, and only then is the message typed.
	code, res := launch("proj | "+fork, idle, []string{fork}, false, false)
	mu.Lock()
	gotClosed, gotPrompts := slices.Clone(closed), slices.Clone(prompts)
	mu.Unlock()
	if code != 200 || res["pane_id"] != "w1:p1" || len(gotClosed) != 0 || !slices.Equal(gotPrompts, []string{"继续"}) {
		t.Fatalf("writable branch: %d %v, closed %v, typed %q", code, res, gotClosed, gotPrompts)
	}

	// A session that is no fork of Calico's reopens without any of this.
	if s.forkBranchOf("codex", resumeArgs("codex", "0b6f3c2e-4444-4222-8333-777788889999"), home, "", "") != nil {
		t.Fatal("an ordinary session was taken for a fork")
	}
}

// A Codex App row Codex forked (forked_from_id, or a paginated fork's
// history_base) that no daemon runs is read-only, with why, and can be taken
// over once nothing runs it; while another writer holds its lock it can be
// neither sent to nor taken over, App up or not. An ordinary row of the same
// app keeps its hint and permissions. Only each row's first line is read.
func TestCodexForkChildRowReadOnly(t *testing.T) {
	const src, f1, f2, f3, p1 = "019a0000-0000-7000-8000-000000000001", "019a0000-0000-7000-8000-0000000000f1",
		"019a0000-0000-7000-8000-0000000000f2", "019a0000-0000-7000-8000-0000000000f3", "019a0000-0000-7000-8000-0000000000a1"
	home := t.TempDir()
	t.Setenv("CODEX_HOME", t.TempDir()) // no daemon
	codexLoadedCache.Lock()
	codexLoadedCache.at = time.Time{}
	codexLoadedCache.Unlock()
	head := func(id string, payload map[string]any) string {
		payload["id"] = id
		b, _ := json.Marshal(map[string]any{"type": "session_meta", "payload": payload})
		p := filepath.Join(home, "rollout-"+id+".jsonl")
		if err := os.WriteFile(p, append(b, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	forked := head(f1, map[string]any{"forked_from_id": src})
	paged := head(f2, map[string]any{"history_mode": "paginated",
		"history_base": map[string]any{"thread_id": src, "end_ordinal_exclusive": 3, "end_byte_offset": 100}})
	plain := head(p1, map[string]any{})
	partial := filepath.Join(home, "rollout-"+f3+".jsonl")
	os.WriteFile(partial, []byte(`{"type":"session_meta","payload":{"id":"`+f3+`","forked_from_id":"`+src+`"`), 0o600)
	if !codexForkChild(forked) || !codexForkChild(paged) || codexForkChild(plain) || codexForkChild(partial) {
		t.Fatal("fork children by their first line")
	}

	row := func(session, path string) desktopRow {
		return desktopRow{id: "cx-" + session, kind: "codex", app: codexClient("codex-tui", home), session: session, cwd: home, path: path, format: "codex"}
	}
	desktopCache.Lock()
	origAt, origRows, origApp := desktopCache.at, desktopCache.rows, desktopCache.app
	desktopCache.Unlock()
	t.Cleanup(func() {
		desktopCache.Lock()
		desktopCache.at, desktopCache.rows, desktopCache.app = origAt, origRows, origApp
		desktopCache.Unlock()
	})
	s := &Server{home: home}
	list := func(appUp bool) map[string]*External {
		desktopCache.Lock()
		desktopCache.at, desktopCache.rows, desktopCache.app = time.Now(), []desktopRow{row(f1, forked), row(p1, plain)}, appUp
		desktopCache.Unlock()
		got := map[string]*External{}
		for _, e := range s.desktopSessions(nil, map[string]bool{}, time.Now()) {
			got[e.Session] = e
		}
		return got
	}
	got := list(false)
	if e := got[f1]; e == nil || e.CanSend || !e.CanTakeOver || !strings.Contains(e.ReadOnly, "分出来的分支") || !strings.Contains(e.ReadOnly, "只能看") {
		t.Fatalf("fork child row: %+v", e)
	}
	if e := got[p1]; e == nil || e.CanSend || e.CanTakeOver || e.ReadOnly != "这个对话现在没有在 Codex 里打开：在 Codex App 里点开它，就能从这里发消息" {
		t.Fatalf("ordinary row changed: %+v", e)
	}

	release := holdCodexLock(t, f1)
	if e := list(true)[f1]; e == nil || e.CanSend || e.CanTakeOver || !strings.Contains(e.ReadOnly, "正被另一个 Codex 客户端") {
		t.Fatalf("held fork child row, App up: %+v", e)
	}
	release()
	if e := list(false)[f1]; e == nil || !e.CanTakeOver {
		t.Fatalf("let go: %+v", e)
	}
	if s.codexThreadLocked(p1) {
		t.Fatal("no lock file: free")
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("CODEX_HOME"), "thread-writer-locks", p1+".lock")); !os.IsNotExist(err) {
		t.Fatalf("a lock file was made: %v", err)
	}
}

// Taking over an outside Codex fork child asks again, uncached, whether the
// daemon runs it or another writer holds it, and refuses without launching
// anything; else it resumes the same thread through the daemon, not as
// Calico's own, and counts only once the pane is seen on it, closing it
// otherwise.
func TestTakeOverCodexForkChecksTheThread(t *testing.T) {
	shortForkChecks(t)
	const fork = "019a0000-0000-7000-8000-0000000000f1"
	var loaded []string
	_, _, dmu := fakeCodexDaemon(t, func(method string, _ map[string]any) any {
		if method == "thread/loaded/list" {
			return map[string]any{"data": loaded}
		}
		return map[string]any{}
	})
	home := t.TempDir()
	stubCodexBin(t, home)
	var mu sync.Mutex
	var created, closed int
	var args []any
	title := ""
	sock := filepath.Join(home, "herdr.sock")
	startFakeHerdrSocket(t, sock, func(method string, p map[string]any) (any, *HerdrError, bool) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "workspace.create":
			created++
			dmu.Lock()
			loaded = []string{fork} // the daemon resumes it for the pane
			dmu.Unlock()
			return map[string]any{"workspace": map[string]any{"workspace_id": "w1"}, "root_pane": map[string]any{"pane_id": "w1:p1"}}, nil, false
		case "agent.start":
			args, _ = p["args"].([]any)
		case "agent.get":
			return map[string]any{"agent": map[string]any{"agent": "codex", "agent_status": "idle", "terminal_title_stripped": title}}, nil, false
		case "pane.read":
			return map[string]any{"read": map[string]any{"text": inputBoxScreen("› ")}}, nil, false
		case "workspace.close":
			closed++
		}
		return map[string]any{}, nil, false
	})
	s := &Server{herdr: newHerdr(sock, "local", home), home: home, dataDir: filepath.Join(home, ".calico")}
	type took struct {
		code            int
		body            string
		created, closed int
		args            []any
	}
	take := func(ttl string, live []string) took {
		t.Helper()
		mu.Lock()
		title, created, closed, args = ttl, 0, 0, nil
		mu.Unlock()
		dmu.Lock()
		loaded = live
		dmu.Unlock()
		rec := httptest.NewRecorder()
		s.takeOverCodexFork(context.Background(), rec, &External{Kind: "codex", Session: fork, Cwd: home})
		mu.Lock()
		defer mu.Unlock()
		return took{rec.Code, rec.Body.String(), created, closed, args}
	}

	release := holdCodexLock(t, fork)
	if r := take("", nil); r.code != 409 || !strings.Contains(r.body, "别的客户端") || r.created != 0 {
		t.Fatalf("held elsewhere: %+v", r)
	}
	release()
	if r := take("", []string{fork}); r.code != 409 || !strings.Contains(r.body, "共享后台") || r.created != 0 {
		t.Fatalf("the daemon runs it: %+v", r)
	}
	if r := take("proj | 11111111-1111-4111-8111-111111111111", nil); r.code != 409 || r.created != 1 || r.closed != 1 {
		t.Fatalf("on another thread: %+v", r)
	}
	r := take("proj | "+fork, nil)
	if r.code != 200 || r.closed != 0 || !slices.Contains(r.args, any("--remote")) || !slices.Contains(r.args, any(fork)) || s.herdr.Born("w1:p1") {
		t.Fatalf("free: %+v, born %v", r, s.herdr.Born("w1:p1"))
	}
}
