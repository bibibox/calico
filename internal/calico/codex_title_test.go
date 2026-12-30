package calico

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCodexTitleThread(t *testing.T) {
	const id = "01a28406-0c93-7641-aca9-b53a30d1e2f3"
	for title, want := range map[string][2]string{
		"work | 01a28406-0c93-7641-aca9-b53a3...": {"work", id[:29]}, // as Codex 0.178 clips it
		"⠋ work | " + id:                          {"⠋ work", id},
		id[:29] + "…":                             {"", id[:29]},
		"Shared Thread Title | dev":               {"Shared Thread Title | dev", ""},
		"fix 01a28406-0c93-7641-aca9-b53a3 later": {"fix 01a28406-0c93-7641-aca9-b53a3 later", ""},
	} {
		if text, prefix := codexTitleThread(title); text != want[0] || prefix != want[1] {
			t.Errorf("codexTitleThread(%q) = %q, %q; want %q, %q", title, text, prefix, want[0], want[1])
		}
	}
	// What Calico shows: the project as before the ID was added, never the ID.
	for title, want := range map[string]string{"⠋ work | " + id: "work", id[:29] + "...": "", "Shared Thread Title | dev": "Shared Thread Title"} {
		if got := cleanTitle(codexTitlePart(title)); got != want {
			t.Errorf("shown title of %q = %q, want %q", title, got, want)
		}
	}
}

// codexV7 is a Codex-like thread ID made at at.
func codexV7(at time.Time, n int) string {
	ms := at.UnixMilli()
	return fmt.Sprintf("%08x-%04x-7000-8000-%012x", ms>>16, ms&0xffff, n)
}

// codexRolloutPath is where writeRollout puts id's rollout.
func codexRolloutPath(root, id string, born time.Time) string {
	d := born.UTC()
	return filepath.Join(root, "sessions", d.Format("2006"), d.Format("01"), d.Format("02"), fmt.Sprintf("rollout-%s-%s.jsonl", d.Format("2006-01-02T15-04-05"), id))
}

type codexTitleFixture struct {
	t      *testing.T
	root   string
	cwd    string
	loaded map[string]codexThreadInfo // what the daemon runs, under mu
	mu     *sync.Mutex
	calls  func() []string
}

func newCodexTitleFixture(t *testing.T) *codexTitleFixture {
	resetClaimedForTest(t)
	resetTitlesForTest(t)
	f := &codexTitleFixture{t: t, loaded: map[string]codexThreadInfo{}}
	sock, calls, mu := fakeCodexDaemon(t, func(method string, p map[string]any) any {
		switch method {
		case "thread/loaded/list":
			var ids []string
			for id := range f.loaded {
				ids = append(ids, id)
			}
			return map[string]any{"data": ids}
		case "thread/read":
			if p["includeTurns"] != false {
				t.Errorf("thread/read with turns: %v", p)
			}
			return map[string]any{"thread": f.loaded[p["threadId"].(string)]}
		}
		return map[string]any{}
	})
	f.mu, f.calls = mu, calls
	f.root = filepath.Dir(filepath.Dir(sock)) // CODEX_HOME
	f.cwd = filepath.Join(f.root, "proj")
	os.MkdirAll(f.cwd, 0o755)
	return f
}

// thread puts a thread on the daemon; its rollout is written only with a message.
func (f *codexTitleFixture) thread(born time.Time, n int, message string) (id, path string) {
	id = codexV7(born, n)
	path = codexRolloutPath(f.root, id, born)
	if message != "" {
		writeRollout(f.t, f.root, id, f.cwd, born, born, `{"type":"event_msg","payload":{"type":"user_message","message":"`+message+`"}}`+"\n")
	}
	f.mu.Lock()
	f.loaded[id] = codexThreadInfo{ID: id, Cwd: f.cwd, Path: path}
	f.mu.Unlock()
	return id, path
}

func (f *codexTitleFixture) detail(title string) agentDetail {
	kind := "codex"
	return agentDetail{Agent: &kind, Cwd: &f.cwd, TerminalTitle: title}
}

func (f *codexTitleFixture) reads() int {
	n := 0
	for _, c := range f.calls() {
		if c == "thread/loaded/list" {
			n++
		}
	}
	return n
}

// settle waits out pane's lookup and returns what it left.
func settle(t *testing.T, s *Server, pane string) codexTitlePane {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		s.codexTitleMu.Lock()
		p, busy := s.codexTitles[pane], s.codexTitleBusy
		var cp codexTitlePane
		if p != nil {
			cp = *p
		}
		s.codexTitleMu.Unlock()
		if !busy && (p == nil || cp.id != "" || cp.fails > 0) {
			return cp
		}
	}
	t.Fatalf("%s: lookup never settled", pane)
	return codexTitlePane{}
}

// Two terminals Calico starts in one folder at once: A stays empty, B gets a
// message. Each gets exactly its own thread, whichever is asked first, even
// before its title shows; A's missing rollout never costs a scan; /new moves B
// on and a reused pane id starts clean.
func TestCodexTitledPanesSameDir(t *testing.T) {
	f := newCodexTitleFixture(t)
	setupTCCGuardTest(t)
	var readDirs atomic.Int64
	tccPermGuard.mu.Lock()
	tccPermGuard.readDirFn = func(p string) ([]os.DirEntry, error) { readDirs.Add(1); return os.ReadDir(p) }
	tccPermGuard.mu.Unlock()

	start := time.Now().Add(-time.Minute)
	h := newHerdr("", "", t.TempDir())
	s := &Server{home: f.root, herdr: h, started: map[string]time.Time{"w1:p1": start, "w2:p1": start}}
	for _, pane := range []string{"w1:p1", "w2:p1"} {
		h.SetBorn(pane, true)
		s.watchCodexTitle(pane, f.cwd)
	}
	idA, pathA := f.thread(start.Add(time.Second), 1, "")
	idB, pathB := f.thread(start.Add(2*time.Second), 2, "hello from B")
	cache := map[string]*transcript{}

	// A asked first, its title not up yet: B's rollout is newer than A and in
	// its folder, and still not A's.
	if tr := s.transcriptFor("w1:p1", "w1:p1", f.detail(""), cache); tr != nil {
		t.Fatalf("A without a title got %s", tr.path)
	}
	if f.reads() != 0 {
		t.Fatal("asked the daemon with no thread to ask about")
	}

	// A's title through agent.get, B's (unclipped) through agent.list.
	titleA := "proj | " + idA[:29] + "..."
	if tr := s.transcriptFor("w1:p1", "w1:p1", f.detail(titleA), cache); tr != nil {
		t.Fatalf("A got %s before its thread was confirmed", tr.path)
	}
	codex := "codex"
	s.recordLiveSessionIDs([]Agent{{PaneID: "w2:p1", Agent: &codex, Cwd: &f.cwd, TerminalTitle: "⠋ proj | " + idB}}, false)
	if p := settle(t, s, "w1:p1"); p.id != idA || p.path != pathA {
		t.Fatalf("A bound %+v, want %s", p, idA)
	}
	if p := settle(t, s, "w2:p1"); p.id != idB || p.path != pathB {
		t.Fatalf("B bound %+v, want %s", p, idB)
	}

	reads, dirs := f.reads(), readDirs.Load()
	for i := 0; i < 20; i++ {
		if tr := s.transcriptFor("w1:p1", "w1:p1", f.detail(titleA), map[string]*transcript{}); tr != nil {
			t.Fatalf("empty A got %s", tr.path)
		}
	}
	if f.reads() != reads || readDirs.Load() != dirs {
		t.Fatalf("empty A: %d more daemon lookups, %d more directory reads", f.reads()-reads, readDirs.Load()-dirs)
	}
	trB := s.transcriptFor("w2:p1", "w2:p1", f.detail("proj | "+idB[:29]+"..."), cache)
	if trB == nil || trB.path != pathB {
		t.Fatalf("B got %v, want %s", trB, pathB)
	}
	if _, ok := s.canBindCodexTitleSession("w9:p1", f.cwd, idB); ok {
		t.Fatal("another pane can take B's thread")
	}

	// A's first message lands where the daemon said it would.
	writeRollout(t, f.root, idA, f.cwd, start.Add(time.Second), time.Now(), "")
	if tr := s.transcriptFor("w1:p1", "w1:p1", f.detail(titleA), cache); tr == nil || tr.path != pathA {
		t.Fatalf("A after its first message got %v", tr)
	}

	// /new in B: B leaves its old thread at once, then takes the new one.
	idC, pathC := f.thread(time.Now(), 3, "")
	titleC := "proj | " + idC[:29] + "..."
	if tr := s.transcriptFor("w2:p1", "w2:p1", f.detail(titleC), cache); tr != nil {
		t.Fatalf("B after /new still shows %s", tr.path)
	}
	if !s.codexTitleLeft("w2:p1", trB) {
		t.Fatal("the chat view would keep B's old thread on show")
	}
	claimed.Lock()
	owner := claimed.m[pathB]
	claimed.Unlock()
	if owner != "" {
		t.Fatalf("B's old rollout still held by %q", owner)
	}
	if p := settle(t, s, "w2:p1"); p.id != idC || p.path != pathC {
		t.Fatalf("B after /new bound %+v, want %s", p, idC)
	}
	if tr := s.transcriptFor("w2:p1", "w2:p1", f.detail(titleC), cache); tr != nil {
		t.Fatalf("B's empty new thread shows %s", tr.path)
	}

	// herdr gives A's pane id to a new terminal Calico starts: nothing of A's carries over.
	s.markStarted("w1:p1")
	h.SetBorn("w1:p1", true)
	if _, ok := s.codexTitleFor("w1:p1"); ok {
		t.Fatal("a reused pane id kept A's thread")
	}
	if path, _ := s.codexTitleTranscript("w1:p1"); path != "" {
		t.Fatalf("reused pane got %s", path)
	}
}

// After a Calico restart a terminal it started is known again by its title.
// A title naming a thread older than the pane, or several threads, binds
// nothing and is asked again only after a pause, as does one whose thread the
// daemon doesn't list yet: it waits for that ID, never a guess.
func TestCodexTitleRestartAndRefusals(t *testing.T) {
	f := newCodexTitleFixture(t)
	start := time.Now().Add(-time.Minute)
	h := newHerdr("", "", t.TempDir())
	h.LoadBorn(map[string]time.Time{"w1:p1": start, "w2:p1": start, "w3:p1": start, "w4:p1": start}, nil)
	s := &Server{home: f.root, herdr: h} // no start times: they died with the old process

	id, path := f.thread(start.Add(time.Second), 1, "")
	if tr := s.transcriptFor("w1:p1", "w1:p1", f.detail("proj | "+id[:29]+"..."), map[string]*transcript{}); tr != nil {
		t.Fatalf("got %s before confirming", tr.path)
	}
	if p := settle(t, s, "w1:p1"); p.id != id || p.path != path {
		t.Fatalf("restarted pane bound %+v, want %s", p, id)
	}

	old, _ := f.thread(start.Add(-time.Hour), 2, "older work")
	s.noteCodexTitle("w2:p1", f.cwd, "proj | "+old[:29]+"...")
	p := settle(t, s, "w2:p1")
	if p.id != "" || p.fails != 1 || !p.retry.After(time.Now()) {
		t.Fatalf("a title naming an older thread: %+v", p)
	}
	if got := s.guessCodex(f.root, "w2:p1", f.cwd); got != "" {
		t.Fatalf("refused pane guessed %s", got)
	}
	reads := f.reads()
	s.noteCodexTitle("w2:p1", f.cwd, "proj | "+old[:29]+"...")
	if settle(t, s, "w2:p1"); f.reads() != reads {
		t.Fatal("asked again right after a refusal")
	}

	// Two threads share a prefix: neither is taken.
	twin := start.Add(3 * time.Second)
	f.thread(twin, 0xaaaaa0000001, "")
	f.thread(twin, 0xaaaaa0000002, "")
	s.noteCodexTitle("w3:p1", f.cwd, "proj | "+codexV7(twin, 0xaaaaa0000001)[:29]+"...")
	if p := settle(t, s, "w3:p1"); p.id != "" || p.fails != 1 {
		t.Fatalf("ambiguous prefix bound %+v", p)
	}

	// A's thread not listed yet: A waits for its ID, and B's newer rollout in
	// the same folder is no guess for it.
	bornA := start.Add(4 * time.Second)
	idA := codexV7(bornA, 9)
	titleA := "proj | " + idA
	f.thread(start.Add(5*time.Second), 10, "hello from B")
	s.noteCodexTitle("w4:p1", f.cwd, titleA)
	if p := settle(t, s, "w4:p1"); p.id != "" || p.fails != 1 || !p.retry.After(time.Now()) {
		t.Fatalf("A before its thread is listed: %+v", p)
	}
	if got := s.guessCodex(f.root, "w4:p1", f.cwd); got != "" {
		t.Fatalf("waiting A guessed %s", got)
	}
	reads = f.reads()
	if s.noteCodexTitle("w4:p1", f.cwd, titleA) == "" {
		t.Fatal("waiting A not keyed by its title")
	}
	if settle(t, s, "w4:p1"); f.reads() != reads {
		t.Fatal("asked again about A right after a miss")
	}

	// Its thread shows up; with the pause cut short A binds it, not B's.
	_, pathA := f.thread(bornA, 9, "")
	s.codexTitleMu.Lock()
	s.codexTitles["w4:p1"].retry = time.Time{}
	s.codexTitleMu.Unlock()
	s.noteCodexTitle("w4:p1", f.cwd, titleA)
	if p := settle(t, s, "w4:p1"); p.id != idA || p.path != pathA {
		t.Fatalf("A bound %+v, want %s", p, idA)
	}
}

// A Codex terminal Calico starts lists once, as its pane, untitled until Codex
// names its thread: neither the shell's launch command nor its project and
// thread ID names it. The App's index lists its thread as soon as Codex records
// it; that row stays out once the title shows the thread, before the daemon
// confirms it and after. Another terminal's thread in the folder, an older one
// a pane's title shows, and the thread of a pane gone stay listed.
func TestCodexTitledPaneListsOnce(t *testing.T) {
	f := newCodexTitleFixture(t)
	start := time.Now().Add(-time.Minute)
	h := newHerdr("", "", t.TempDir())
	s := &Server{home: f.root, herdr: h, started: map[string]time.Time{"w1:p1": start, "w2:p1": start}}
	for _, pane := range []string{"w1:p1", "w2:p1"} {
		h.SetBorn(pane, true)
		s.watchCodexTitle(pane, f.cwd)
	}
	mine, other, older := codexV7(start.Add(time.Second), 1), codexV7(start.Add(2*time.Second), 2), codexV7(start.Add(-time.Hour), 3)
	titleMine := "⠋ proj | " + mine[:29] + "..."

	for _, tt := range []string{"run_with_proxy codex --remote unix:///tmp/codex.sock -c " + codexThreadTitleArg, "Codex", titleMine} {
		if got := s.terminalTopic("w1:p1", "codex", tt); got != "" {
			t.Errorf("topic from %q = %q", tt, got)
		}
	}
	if got := s.terminalTopic("w9:p1", "codex", "Fix login | dev"); got != "Fix login" {
		t.Errorf("a terminal Calico didn't start: topic %q", got)
	}

	desktopCache.Lock()
	origAt, origRows, origApp := desktopCache.at, desktopCache.rows, desktopCache.app
	desktopCache.Unlock()
	t.Cleanup(func() {
		desktopCache.Lock()
		desktopCache.at, desktopCache.rows, desktopCache.app = origAt, origRows, origApp
		desktopCache.Unlock()
	})
	listed := func() string {
		var rows []desktopRow
		for _, id := range []string{mine, other, older} {
			rows = append(rows, desktopRow{id: "cx-" + id, kind: "codex", app: codexClient("codex-tui", f.cwd), session: id, cwd: f.cwd})
		}
		desktopCache.Lock()
		desktopCache.at, desktopCache.rows, desktopCache.app = time.Now(), rows, false
		desktopCache.Unlock()
		var ids []string
		for _, e := range s.desktopSessions(nil, map[string]bool{}, time.Now()) {
			ids = append(ids, e.Session)
		}
		return strings.Join(ids, " ")
	}
	all := strings.Join([]string{mine, other, older}, " ")
	if got := listed(); got != all {
		t.Fatalf("before any title: %s", got)
	}

	// The title shows the thread the daemon doesn't list yet; w2 was /resumed onto an older one.
	s.noteCodexTitle("w1:p1", f.cwd, titleMine)
	s.noteCodexTitle("w2:p1", f.cwd, "proj | "+older)
	settle(t, s, "w2:p1")
	if p := settle(t, s, "w1:p1"); p.id != "" || p.fails != 1 {
		t.Fatalf("w1 before the daemon lists its thread: %+v", p)
	}
	if got, want := listed(), other+" "+older; got != want {
		t.Fatalf("by the title's prefix: %s, want %s", got, want)
	}

	f.thread(start.Add(time.Second), 1, "")
	s.codexTitleMu.Lock()
	s.codexTitles["w1:p1"].retry = time.Time{}
	s.codexTitleMu.Unlock()
	s.noteCodexTitle("w1:p1", f.cwd, titleMine)
	if p := settle(t, s, "w1:p1"); p.id != mine {
		t.Fatalf("w1 bound %+v, want %s", p, mine)
	}
	if got, want := listed(), other+" "+older; got != want {
		t.Fatalf("by the confirmed thread: %s, want %s", got, want)
	}

	h.SetBorn("w1:p1", false) // gone a while
	if got := listed(); got != all {
		t.Fatalf("its pane gone: %s", got)
	}
}

// historyForTest makes rows this computer's history.
func historyForTest(t *testing.T, rows ...*Ended) {
	t.Helper()
	history.Lock()
	orig, origLoaded := history.list, history.loaded
	history.list, history.loaded = rows, true
	history.Unlock()
	t.Cleanup(func() {
		history.Lock()
		history.list, history.loaded = orig, origLoaded
		history.Unlock()
	})
}

// A thread Calico started, put in history and reopened from there, runs in a
// pane as `codex --remote … -c <title> resume <id>`, older than the pane. The
// Hub restarts before watchEndings forgets its history row: only the born mark
// is left, herdr names no session and the title is clipped. The pane's live
// argv, asked once in the background lookup, makes the thread its own; the
// chat and the App index's dedup go by it, and the row stays for watchEndings
// to forget, keeping the thread from other panes meanwhile. A title's older
// thread binds nothing when the argv doesn't resume it (a fresh launch, another
// thread) or another pane holds it.
func TestCodexResumedThreadAfterHubRestart(t *testing.T) {
	f := newCodexTitleFixture(t)
	old, oldPath := f.thread(time.Now().Add(-150*time.Minute), 1, "earlier work")
	other, _ := f.thread(time.Now().Add(-140*time.Minute), 2, "other work")
	held, _ := f.thread(time.Now().Add(-130*time.Minute), 3, "held work")
	var rows []*Ended
	for _, id := range []string{old, other, held} {
		rows = append(rows, &Ended{Kind: "codex", Session: id, CalicoBorn: true, Reason: "off_duty"})
	}
	historyForTest(t, rows...)
	resume := func(id string) []string {
		return []string{"/Users/me/.local/bin/codex", "--remote", "unix:///tmp/cx/app-server-control.sock", "-c", codexThreadTitleArg, "resume", id}
	}
	argv := map[string][]string{
		"w2Q:p1": resume(old),
		"w3:p1":  resume(old)[:5], // fresh, then /resume in its TUI
		"w4:p1":  resume(old),     // then /resume
		"w5:p1":  resume(held),
	}
	titled := map[string]string{"w2Q:p1": old, "w3:p1": other, "w4:p1": other, "w5:p1": held}

	var mu sync.Mutex
	asked := map[string]int{}
	sock := filepath.Join(t.TempDir(), "herdr.sock")
	startFakeHerdrSocket(t, sock, func(method string, p map[string]any) (any, *HerdrError, bool) {
		if method != "pane.process_info" {
			return map[string]any{}, nil, false
		}
		pane := p["pane_id"].(string)
		mu.Lock()
		asked[pane]++
		mu.Unlock()
		return map[string]any{"process_info": map[string]any{"pane_id": pane, "foreground_processes": []map[string]any{
			{"pid": 20, "name": "codex", "argv": argv[pane]},
		}}}, nil, false
	})
	h := newHerdr(sock, "local", f.root)
	born := map[string]time.Time{}
	for pane := range titled {
		born[pane] = time.Now().Add(-10 * time.Minute)
	}
	h.LoadBorn(born, nil)
	s := &Server{herdr: h, home: f.root, sup: &Super{dir: t.TempDir()}}
	s.rememberPaneSession("w6:p1", "codex", held)
	codex := "codex"
	var agents []Agent
	for pane, id := range titled {
		agents = append(agents, Agent{PaneID: pane, Agent: &codex, Cwd: &f.cwd, TerminalTitle: "calico | " + id[:29] + "..."})
	}
	s.recordLiveSessionIDs(agents, false)

	if p := settle(t, s, "w2Q:p1"); p.id != old || p.path != oldPath {
		t.Fatalf("after the restart: %+v, want %s", p, old)
	}
	for _, refused := range []string{"w3:p1", "w4:p1", "w5:p1"} {
		if p := settle(t, s, refused); p.id != "" || p.fails != 1 {
			t.Fatalf("%s bound an older thread: %+v", refused, p)
		}
	}
	for range 3 {
		if tr := s.transcriptFor("w2Q:p1", "w2Q:p1", f.detail("calico | "+old[:29]+"..."), map[string]*transcript{}); tr == nil || tr.path != oldPath {
			t.Fatalf("the chat shows %v, want %s", tr, oldPath)
		}
	}
	if !s.codexTitleHolds(old) || s.codexTitleHolds(other) {
		t.Fatalf("App index dedup: holds old %v, other %v", s.codexTitleHolds(old), s.codexTitleHolds(other))
	}
	mu.Lock()
	n := asked["w2Q:p1"]
	mu.Unlock()
	if n != 1 {
		t.Fatalf("asked the pane's argv %d times, want once", n)
	}
	if !s.collectExcludedSessions("codex", "w9:p1")[old] {
		t.Fatal("the history row no longer keeps the thread from other panes")
	}
}

// A `codex resume` launch binds its pane to the older thread while the thread's
// history row is still there: the App index doesn't list it again while the
// daemon confirms it, and it is confirmed. /new drops the binding with the
// thread, so the pane never shows the resumed thread again.
func TestCodexResumeBinding(t *testing.T) {
	f := newCodexTitleFixture(t)
	old, oldPath := f.thread(time.Now().Add(-time.Hour), 1, "earlier work")
	historyForTest(t, &Ended{Kind: "codex", Session: old, CalicoBorn: true, Reason: "off_duty"})
	h := newHerdr("", "", t.TempDir())
	s := &Server{home: f.root, herdr: h, sup: &Super{dir: t.TempDir()}, started: map[string]time.Time{"w1:p1": time.Now().Add(-time.Minute)}}
	h.SetBorn("w1:p1", true)
	s.rememberPaneSession("w1:p1", "codex", old) // as preparePaneLaunch binds `resume <old>`
	s.watchCodexTitle("w1:p1", f.cwd)
	s.codexTitleMu.Lock()
	s.codexTitleBusy = true // the daemon's answer is still to come
	s.codexTitleMu.Unlock()
	s.noteCodexTitle("w1:p1", f.cwd, "proj | "+old[:29]+"...")
	if !s.codexTitleHolds(old) {
		t.Fatal("the App index lists the resumed thread again while the daemon confirms it")
	}
	s.lookupCodexTitles()
	if p, _ := s.codexTitleFor("w1:p1"); p.id != old || p.path != oldPath {
		t.Fatalf("resumed pane: %+v, want %s", p, old)
	}

	nu, _ := f.thread(time.Now(), 2, "")
	s.noteCodexTitle("w1:p1", f.cwd, "proj | "+nu[:29]+"...")
	if b := s.boundSessionFor("codex", "w1:p1"); b != "" {
		t.Fatalf("after /new still bound to %s", b)
	}
	if got := s.guessCodex(f.root, "w1:p1", f.cwd); got != "" {
		t.Fatalf("after /new shows %s", got)
	}
}

func TestCodexTitleStrictForm(t *testing.T) {
	const id = "01a28406-0c93-7641-aca9-b53a30d1e2f3"
	for _, title := range []string{
		"Shared | " + id[:29],         // clipped without an ellipsis
		"Shared | " + id[:28] + "...", // clipped too short
		"notes on " + id,              // not its own " | " item
		"Shared |" + id,
		"Shared | " + strings.ToUpper(id),
	} {
		if _, prefix := codexTitleThread(title); prefix != "" {
			t.Errorf("%q read as thread %q", title, prefix)
		}
	}
}

// Calico restarts while the daemon's socket is gone: a titled terminal waits
// instead of guessing, and binds once the socket is back. In that one lookup a
// failed read costs only its own pane. A remote pane of the same id and a
// prune keep a live pane's thread; a gone pane's is dropped.
func TestCodexTitleRestartWithoutDaemon(t *testing.T) {
	resetClaimedForTest(t)
	resetTitlesForTest(t)
	start := time.Now().Add(-time.Minute)
	idA, idB, idC := codexV7(start.Add(time.Second), 1), codexV7(start.Add(2*time.Second), 2), codexV7(start.Add(3*time.Second), 3)
	threads := map[string]any{}
	sock, calls, mu := fakeCodexDaemon(t, func(method string, p map[string]any) any {
		switch method {
		case "thread/loaded/list":
			return map[string]any{"data": []string{idA, idB, idC}}
		case "thread/read":
			return map[string]any{"thread": threads[p["threadId"].(string)]}
		}
		return map[string]any{}
	})
	root := filepath.Dir(filepath.Dir(sock))
	cwd := filepath.Join(root, "proj")
	mu.Lock()
	threads[idA] = codexThreadInfo{ID: idA, Cwd: cwd, Path: codexRolloutPath(root, idA, start.Add(time.Second))}
	threads[idB] = codexThreadInfo{ID: idB, Cwd: cwd, Path: codexRolloutPath(root, idB, start.Add(2*time.Second))}
	threads[idC] = "unloaded" // its read fails
	mu.Unlock()
	writeRollout(t, root, idB, cwd, start.Add(2*time.Second), time.Now(), `{"type":"event_msg","payload":{"type":"user_message","message":"hello from B"}}`+"\n")

	h := newHerdr("", "", t.TempDir())
	h.LoadBorn(map[string]time.Time{"w1:p1": start, "w2:p1": start, "w3:p1": start}, nil)
	s := &Server{home: root, herdr: h}

	if err := os.Rename(sock, sock+".gone"); err != nil {
		t.Fatal(err)
	}
	titleA := "proj | " + idA[:29] + "..."
	s.noteCodexTitle("w1:p1", cwd, titleA)
	if p := settle(t, s, "w1:p1"); p.id != "" || p.fails != 1 {
		t.Fatalf("A without a daemon: %+v", p)
	}
	if got := s.guessCodex(root, "w1:p1", cwd); got != "" {
		t.Fatalf("A guessed %s", got)
	}

	if err := os.Rename(sock+".gone", sock); err != nil {
		t.Fatal(err)
	}
	s.codexTitleMu.Lock()
	s.codexTitles["w1:p1"].retry = time.Time{}
	s.codexTitleBusy = true // all three in the lookup below
	s.codexTitleMu.Unlock()
	s.noteCodexTitle("w1:p1", cwd, titleA)
	s.noteCodexTitle("w2:p1", cwd, "proj | "+idB)
	s.noteCodexTitle("w3:p1", cwd, "proj | "+idC)
	s.lookupCodexTitles()
	for pane, want := range map[string]string{"w1:p1": idA, "w2:p1": idB, "w3:p1": ""} {
		if p, _ := s.codexTitleFor(pane); p.id != want || want == "" && p.fails != 1 {
			t.Errorf("%s: %+v, want %q", pane, p, want)
		}
	}
	lists := 0
	for _, c := range calls() {
		if c == "thread/loaded/list" {
			lists++
		}
	}
	if lists != 1 {
		t.Errorf("listed the daemon's threads %d times", lists)
	}

	s.forgetCodexTitle("w1:p1@remote")
	h.SetBorn("w2:p1", false) // what pruneRuns does to a pane gone a while
	s.pruneCodexTitles()
	if p, ok := s.codexTitleFor("w1:p1"); !ok || p.id != idA {
		t.Fatalf("A lost its thread: %+v", p)
	}
	if s.codexTitles["w2:p1"] != nil {
		t.Fatal("a gone pane kept its thread")
	}
}

// A chat opened right after a Calico restart, its thread still being confirmed,
// goes straight to its messages: never told first it is ready for a first one.
// A confirmed thread nobody has written to is.
func TestCodexTitleRestartChatNotReadyFirst(t *testing.T) {
	f := newCodexTitleFixture(t)
	start := time.Now().Add(-time.Minute)
	for n, c := range []struct{ message, want string }{{"hello", "patch"}, {"", "log"}} {
		id, _ := f.thread(start.Add(time.Duration(n+1)*time.Second), n+1, c.message) // a second apart, or their clipped titles read the same
		mock := &streamChatMockHerdr{kind: "codex", status: "idle", cwd: f.cwd, screen: "› ", title: "proj | " + id[:29] + "..."}
		h := newHerdr("", "", t.TempDir())
		h.local.conn = mock.conn()
		h.LoadBorn(map[string]time.Time{"w1:p1": start}, nil)
		s := &Server{home: f.root, herdr: h}

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		req := httptest.NewRequest("GET", "/api/panes/w1:p1/chat", nil).WithContext(ctx)
		req.SetPathValue("id", "w1:p1")
		rec, done := newSSETestRecorder(), make(chan struct{})
		go func() { defer close(done); s.streamChat(rec, req) }()
		got := ""
		for got == "" && ctx.Err() == nil {
			select {
			case <-rec.flushed:
			case <-ctx.Done():
			}
			for _, e := range rec.events() {
				if e.Event == "patch" || e.Event == "log" {
					got = e.Event
					break
				}
			}
		}
		cancel()
		<-done
		if got != c.want {
			t.Errorf("message %q: %q came first, want %q", c.message, got, c.want)
		}
	}
}
