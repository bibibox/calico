package calico

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseEtime(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"05:07":      5*time.Minute + 7*time.Second,
		"01:06:25":   time.Hour + 6*time.Minute + 25*time.Second,
		"2-03:00:01": 51*time.Hour + time.Second,
	} {
		if got := parseEtime(in); got != want {
			t.Errorf("%s: %v, want %v", in, got, want)
		}
	}
}

func TestProgName(t *testing.T) {
	for want, args := range map[string][]string{
		"claude": {"/Users/x/.local/bin/claude", "--resume", "id"},
		"codex":  {"node", "/usr/lib/node_modules/@openai/codex/bin/codex.js"},
		"zsh":    {"-zsh"},
	} {
		if got := progName(args); got != want {
			t.Errorf("%v: %q, want %q", args, got, want)
		}
	}
}

// Via names the route sendExternal takes, for the page to say: a resting
// "Codex 终端" thread the shared service runs goes through that service, not
// the App; the App's message bus only while the App is up; a Codex App thread
// nothing runs is continued by the service in the background. A terminal Codex
// and a Claude inbox name theirs; a session that can't be sent to names none.
func TestExternalViaNamesTheRoute(t *testing.T) {
	const loaded, resting = "019b0000-0000-7000-8000-0000000000a1", "019b0000-0000-7000-8000-0000000000a2"
	fakeCodexDaemon(t, func(method string, _ map[string]any) any {
		if method == "thread/loaded/list" {
			return map[string]any{"data": []string{loaded}}
		}
		return map[string]any{}
	})
	forgetLoaded := func() {
		codexLoadedCache.Lock()
		codexLoadedCache.at = time.Time{}
		codexLoadedCache.Unlock()
	}
	forgetLoaded()
	t.Cleanup(forgetLoaded)
	desktopCache.Lock()
	origAt, origRows, origApp := desktopCache.at, desktopCache.rows, desktopCache.app
	desktopCache.Unlock()
	t.Cleanup(func() {
		desktopCache.Lock()
		desktopCache.at, desktopCache.rows, desktopCache.app = origAt, origRows, origApp
		desktopCache.Unlock()
	})
	home := t.TempDir()
	s := &Server{home: home}
	rows := []desktopRow{
		{id: "cx-" + loaded, kind: "codex", app: codexClient("codex-tui", home), session: loaded, cwd: home},
		{id: "cx-" + resting, kind: "codex", app: codexClient("", home), session: resting, cwd: home},
	}
	via := func(appUp bool) map[string]string {
		desktopCache.Lock()
		desktopCache.at, desktopCache.rows, desktopCache.app = time.Now(), rows, appUp
		desktopCache.Unlock()
		got := map[string]string{}
		for _, e := range s.desktopSessions(nil, map[string]bool{}, time.Now()) {
			if !e.CanSend || e.Live {
				t.Fatalf("resting rows that take messages: %+v", e)
			}
			got[e.Session] = e.Via
		}
		return got
	}
	if got := via(false); got[loaded] != "daemon" || got[resting] != "bg" {
		t.Fatalf("no App: %v", got)
	}
	if got := via(true); got[loaded] != "app" || got[resting] != "app" {
		t.Fatalf("App up: %v", got)
	}

	term := &External{Kind: "codex", PID: 42, Session: loaded}
	inbox := &External{Kind: "claude", reg: &claudeReg{SessionID: "c1", Socket: "/tmp/c1.sock", Protocol: 1}}
	old := &External{Kind: "claude", reg: &claudeReg{SessionID: "c2"}}
	for _, e := range []*External{term, inbox, old} {
		s.reachable(e)
	}
	if term.Via != "daemon" || inbox.Via != "inbox" || old.CanSend || old.Via != "" {
		t.Fatalf("terminal %q, inbox %q, no inbox %v %q", term.Via, inbox.Via, old.CanSend, old.Via)
	}
	if b, _ := json.Marshal(term); !strings.Contains(string(b), `"via":"daemon"`) {
		t.Fatalf("the page is not told: %s", b)
	}
}

// CALICO_EXTERNAL=1 go test -run TestExternalLive -v prints what this machine finds.
func TestExternalLive(t *testing.T) {
	if os.Getenv("CALICO_EXTERNAL") == "" {
		t.Skip("set CALICO_EXTERNAL=1")
	}
	home, _ := os.UserHomeDir()
	s := &Server{home: home, herdr: newHerdr(filepath.Join(home, ".calico", "herdr.sock"), "", home)}
	for _, e := range s.externalSessions() {
		t.Logf("%s app=%q cwd=%s session=%s title=%q path=%s", e.ID, e.App, e.Cwd, e.Session, e.Title, e.path)
	}
}

func TestCodexTranscriptMarkedOnlyByFirstPrompt(t *testing.T) {
	root, now := t.TempDir(), time.Now()
	external := writeCodexRolloutWithPrompt(t, root, "external", root, now, now, "Review the router code", nil)
	appendLine(t, external, `{"type":"event_msg","payload":{"type":"item_completed","item":{"type":"CommandExecution","aggregated_output":"[calico] Session start."}}}`)
	appendLine(t, external, `{"type":"event_msg","payload":{"type":"user_message","message":"Explain Local collaboration notes"}}`)
	if calicoTranscriptMarked(external) {
		t.Error("tool output or follow-up hid an external Codex session")
	}

	router := writeRollout(t, root, "router", root, now, now, "")
	if calicoTranscriptMarked(router) {
		t.Error("header alone marked the session as internal")
	}
	appendLine(t, router, `{"type":"event_msg","payload":{"type":"user_message","message":"[calico] Session start."}}`)
	if !calicoTranscriptMarked(router) {
		t.Error("missed the first prompt after discovering a header-only rollout")
	}
}

func TestLocateExternalCodex(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CODEX_HOME", root)
	now := time.Now().Truncate(time.Second)
	writeRollout(t, root, "old", "/a", now, now.Add(-time.Minute), "")
	pathA := writeRollout(t, root, "current", "/a", now, now, "")
	pathB := writeRollout(t, root, "other", "/b", now, now.Add(time.Minute), "")
	tests := []struct {
		cwd              string
		start            time.Time
		wantPath, wantID string
	}{
		{"/a", now.Add(-time.Hour), pathA, "current"},
		{"/a", now.Add(5 * time.Second), pathA, "current"},
		{"/a", now.Add(6 * time.Second), "", ""},
		{"/b", now, pathB, "other"},
		{"/missing", now, "", ""},
	}
	var sessions []*External
	for _, tc := range tests {
		sessions = append(sessions, &External{Kind: "codex", Cwd: tc.cwd, Started: tc.start})
	}
	s := &Server{}
	s.locateExternalCodex(sessions, nil)
	for i, tc := range tests {
		e := sessions[i]
		if e.path != tc.wantPath || e.Session != tc.wantID || (e.format == "codex") != (tc.wantPath != "") {
			t.Errorf("cwd %s, start %v: got (%q, %q, %q), want path %q and session %q",
				tc.cwd, tc.start, e.path, e.Session, e.format, tc.wantPath, tc.wantID)
		}
	}
	// The newest rollout in /a is a Calico pane's: a terminal there keeps its own.
	e := &External{Kind: "codex", Cwd: "/a", Started: now.Add(-time.Hour)}
	s.locateExternalCodex([]*External{e}, map[string]bool{"current": true})
	if e.Session != "old" {
		t.Errorf("a pane's rollout went to a terminal process: got %q, want %q", e.Session, "old")
	}
}

// A Claude Code that registered no session is found by its folder, not by
// another whose Chinese name Claude Code logs under the same slug.
func TestLocateExternalClaudeByFolder(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	now := time.Now()
	write := func(id, cwd string, mod time.Time) string {
		p := filepath.Join(root, "projects", claudeProjectSlug(cwd), id+".jsonl")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(`{"type":"user","cwd":"`+cwd+`","message":{"content":"hi"}}`+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
		return p
	}
	want := write("mine", "/w/项目甲", now)
	write("other", "/w/资料乙", now.Add(time.Second))
	e := &External{Kind: "claude", Cwd: "/w/项目甲", Started: now}
	(&Server{home: t.TempDir()}).locateExternal(e, &proc{pid: 1})
	if e.path != want || e.Session != "mine" {
		t.Fatalf("got %q, session %q; want %q", e.path, e.Session, want)
	}
}
