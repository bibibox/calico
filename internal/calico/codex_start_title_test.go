package calico

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// A titled Codex terminal names its thread in agent.start's own reply: the App's
// index can't list that thread twice before the first agent.get. A reply that
// doesn't decode still counts as one start, never retried.
func TestCodexStartReplyTitle(t *testing.T) {
	f := newCodexTitleFixture(t)
	home := t.TempDir()
	prev, had := binCache.Load("codex")
	binCache.Store("codex", writeExecutable(t, home, "codex", "#!/bin/sh\nexit 0\n"))
	t.Cleanup(func() {
		if had {
			binCache.Store("codex", prev)
		} else {
			binCache.Delete("codex")
		}
	})

	id := codexV7(time.Now().Add(time.Minute), 1)
	var mu sync.Mutex
	ws, starts := 0, 0
	reply := any(nil)
	sock := filepath.Join(home, "herdr.sock")
	startFakeHerdrSocket(t, sock, func(method string, _ map[string]any) (any, *HerdrError, bool) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "workspace.create":
			ws++
			w := "w" + itoa(ws)
			return map[string]any{"workspace": map[string]any{"workspace_id": w}, "root_pane": map[string]any{"pane_id": w + ":p1"}}, nil, false
		case "agent.start":
			starts++
			return reply, nil, false
		}
		return map[string]any{}, nil, false
	})
	s := &Server{herdr: newHerdr(sock, "local", home), home: home, dataDir: filepath.Join(home, ".calico")}
	start := func(r any) string {
		t.Helper()
		mu.Lock()
		reply, starts = r, 0
		mu.Unlock()
		pane, _, _, err := s.startAgentWithAnchor(context.Background(), "", "codex", "", f.cwd, "", []string{"-c", codexThreadTitleArg}, "", startAgentAnchor{born: true})
		mu.Lock()
		defer mu.Unlock()
		if err != nil || starts != 1 {
			t.Fatalf("reply %v: err %v after %d agent.start", r, err, starts)
		}
		return pane
	}

	pane := start(map[string]any{"agent": map[string]any{"agent": "codex", "terminal_title_stripped": "proj | " + id[:29] + "..."}})
	if p, _ := s.codexTitleFor(pane); p.prefix != id[:29] || !s.codexTitleHolds(id) {
		t.Fatalf("after start %s: %+v, holds %v", pane, p, s.codexTitleHolds(id))
	}
	if pane := start(map[string]any{"agent": "codex"}); pane == "" {
		t.Fatal("no pane")
	}
}
