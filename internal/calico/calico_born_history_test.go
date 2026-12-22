package calico

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A conversation started in a Calico pane stays Calico's history once the pane
// ends: its resting copy in an app's index (a Codex pane joined to the shared
// daemon) is not listed again, unless it runs elsewhere now. One taken over
// from elsewhere goes back to its app.
func TestCalicoBornConversationStaysInCalicoHistory(t *testing.T) {
	history.Lock()
	orig, origLoaded := history.list, history.loaded
	history.list = []*Ended{
		{Kind: "codex", Session: "born", CalicoBorn: true},
		{Kind: "codex", Session: "taken-over"},
	}
	history.loaded = true
	history.Unlock()
	t.Cleanup(func() {
		history.Lock()
		history.list, history.loaded = orig, origLoaded
		history.Unlock()
	})

	h := newHerdr("", "", t.TempDir())
	s := &Server{herdr: h}
	var got []string
	for _, e := range s.filterCalicoOwnedExternal([]*External{
		{ID: "born-resting", Kind: "codex", Session: "born"},
		{ID: "born-running", Kind: "codex", Session: "born", Live: true},
		{ID: "taken-over", Kind: "codex", Session: "taken-over"},
		{ID: "born-other-kind", Kind: "claude", Session: "born"}, // the same native id in another app is another session
	}) {
		got = append(got, e.ID)
	}
	if want := []string{"born-running", "taken-over", "born-other-kind"}; !slices.Equal(got, want) {
		t.Fatalf("kept %v, want %v", got, want)
	}

	// "Continue this session" keeps it Calico's from launch on.
	if !s.continuesCalicoBorn(resumeArgs("codex", "born")) || s.continuesCalicoBorn(resumeArgs("codex", "taken-over")) {
		t.Fatal("only resuming a conversation Calico started is Calico's")
	}

	// A reused pane id starts unmarked; a gone pane's mark outlives a list
	// taken before it was made, then goes.
	h.SetBorn("w1:p1", true)
	s.markStarted("w1:p1")
	h.SetBorn("w2:p1", true)
	all := func(string) bool { return true }
	h.pruneRuns(map[string]bool{}, all)
	if h.Born("w1:p1") || !h.Born("w2:p1") {
		t.Fatal("a reused pane kept its mark, or a new mark was pruned at once")
	}
	h.born["w2:p1"] = time.Now().Add(-2 * time.Minute)
	if h.pruneRuns(map[string]bool{}, all); h.Born("w2:p1") {
		t.Fatal("a gone pane kept its mark")
	}
}

// A fresh launch through a TUI plugin, or a built-in whose engine override
// starts it as a custom command, is Calico's conversation too.
func TestFreshCustomCommandLaunchIsCalicoBorn(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	for _, id := range []string{"my-tui", "codex"} {
		home := t.TempDir()
		dataDir := filepath.Join(home, ".calico")
		if err := os.MkdirAll(filepath.Join(dataDir, "agents"), 0o700); err != nil {
			t.Fatal(err)
		}
		launcher := writeExecutable(t, home, "launcher", "#!/bin/sh\nexit 0\n")
		manifest := `{"id":"` + id + `","protocol":"tui","command":"` + launcher + `","detect_as":"codex"}`
		if err := os.WriteFile(filepath.Join(dataDir, "agents", id+".json"), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
		sock := filepath.Join(home, "herdr.sock")
		startFakeHerdrSocket(t, sock, func(method string, _ map[string]any) (any, *HerdrError, bool) {
			switch method {
			case "workspace.create":
				return map[string]any{"workspace": map[string]any{"workspace_id": "w1"}, "root_pane": map[string]any{"pane_id": "w1:p1"}}, nil, false
			case "agent.get":
				return map[string]any{"agent": map[string]any{"agent": "codex", "agent_status": "idle"}}, nil, false
			}
			return map[string]any{}, nil, false
		})
		s := &Server{herdr: newHerdr(sock, "local", home), home: home, dataDir: dataDir}
		rec := httptest.NewRecorder()
		s.launchAgent(rec, httptest.NewRequest(http.MethodPost, "/api/agents", strings.NewReader(`{"kind":"`+id+`","name":"mine","cwd":"`+home+`"}`)))
		if rec.Code != http.StatusOK || !s.herdr.Born("w1:p1") || !s.isCustomCommandPane("w1:p1") {
			t.Fatalf("%s: launch = %d %s, born = %v; want a born custom-command pane", id, rec.Code, rec.Body, s.herdr.Born("w1:p1"))
		}
	}
}
