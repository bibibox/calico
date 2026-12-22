package calico

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// After a Hub restart two personal Claude panes in one directory lost their
// --session-id bindings and herdr reports no agent_session; guessing alone
// would hand both panes the newest log. Their live argv names each session.
func TestGuessClaudeRecoversBornPaneSessionFromArgv(t *testing.T) {
	resetClaimedForTest(t)
	home := t.TempDir()
	root := filepath.Join(home, ".claude")
	cwd := filepath.Join(home, "repo")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	idA := "aaaaaaaa-1111-4111-8111-111111111111"
	idB := "bbbbbbbb-2222-4222-8222-222222222222"
	now := time.Now()
	slug := claudeProjectSlug(cwd)
	pA := writeClaudeSession(t, root, slug, idA+".jsonl", claudeMainLines(idA, cwd, now.Add(-2*time.Minute), "first"), now.Add(-time.Minute))
	pB := writeClaudeSession(t, root, slug, idB+".jsonl", claudeMainLines(idB, cwd, now.Add(-90*time.Second), "second"), now)

	argv := map[string][]string{
		"w1:p1": {"claude", "--model", "opus", "--effort", "xhigh", "--session-id", idA, "--settings", "{}"},
		"w2:p1": {"node", "/usr/local/bin/claude", "--resume", idB},
	}
	var mu sync.Mutex
	queries := map[string]int{}
	sock := filepath.Join(home, "herdr.sock")
	startFakeHerdrSocket(t, sock, func(method string, p map[string]any) (any, *HerdrError, bool) {
		if method != "pane.process_info" {
			return map[string]any{}, nil, false
		}
		pane, _ := p["pane_id"].(string)
		mu.Lock()
		queries[pane]++
		mu.Unlock()
		return map[string]any{"process_info": map[string]any{"pane_id": pane, "foreground_processes": []map[string]any{
			{"pid": 20, "name": "claude", "argv": argv[pane]},
		}}}, nil, false
	})
	s := &Server{herdr: newHerdr(sock, "local", home), home: home}
	s.herdr.SetBorn("w1:p1", true)
	s.herdr.SetBorn("w2:p1", true)

	for range 2 { // the second round must ride the recovered binding
		if got := s.guessClaude(root, "w1:p1", cwd); got != pA {
			t.Fatalf("w1 got %q, want %q", got, pA)
		}
		if got := s.guessClaude(root, "w2:p1", cwd); got != pB {
			t.Fatalf("w2 got %q, want %q", got, pB)
		}
	}
	// A pane this Hub did not start (e.g. a worker) keeps plain guessing.
	s.guessClaude(root, "w3:p1", cwd)
	mu.Lock()
	defer mu.Unlock()
	if queries["w1:p1"] != 1 || queries["w2:p1"] != 1 || queries["w3:p1"] != 0 {
		t.Fatalf("process_info queries = %v, want w1/w2 once and w3 never", queries)
	}
}
