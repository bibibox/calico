package calico

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A Codex fork is confirmed by its last native turn, asked of the shared
// daemon when it connects, else of a stdio app-server that only lists the
// fork's turns: it must be the point's tail, never none, another or an empty one.
func TestCodexForkHoldsAsksDaemonElseStdio(t *testing.T) {
	const id = "aaaaaaaa-0000-4000-8000-000000000301"
	dir := t.TempDir()
	asked := filepath.Join(dir, "asked")
	t.Setenv("CX_ASKED", asked)
	bin := writeExecutable(t, dir, "codex", `#!/bin/sh
while IFS= read -r line; do
  printf '%s\n' "$line" >> "$CX_ASKED"
  case "$line" in
    *'"id":1'*) echo '{"id":1,"result":{}}' ;;
    *'"id":2'*) printf '{"id":2,"result":%s}\n' "$CX_TURNS" ;;
  esac
done
`)
	prev, had := binCache.Load("codex")
	binCache.Store("codex", bin)
	t.Cleanup(func() {
		if had {
			binCache.Store("codex", prev)
		} else {
			binCache.Delete("codex")
		}
	})
	s := &Server{home: dir}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	fakeCodexDaemon(t, func(method string, p map[string]any) any {
		if method == "thread/turns/list" && p["threadId"] == id {
			return map[string]any{"data": []map[string]any{{"id": "t2"}}}
		}
		return map[string]any{}
	})
	if err := s.codexForkHolds(ctx, id, "t2"); err != nil {
		t.Fatalf("daemon: %v", err)
	}
	if _, err := os.Stat(asked); err == nil {
		t.Fatal("a stdio app-server ran while the daemon answered")
	}

	dead := t.TempDir() // a socket nothing listens on
	os.MkdirAll(filepath.Join(dead, "app-server-control"), 0o700)
	os.WriteFile(filepath.Join(dead, "app-server-control", "app-server-control.sock"), nil, 0o600)
	t.Setenv("CODEX_HOME", dead)
	for _, c := range []struct {
		turns, tail string
		ok          bool
	}{
		{`{"data":[{"id":"t2"}]}`, "t2", true},
		{`{"data":[{"id":"t1"}]}`, "t2", false},
		{`{"data":[]}`, "t2", false},
		{`{"data":[{"id":""}]}`, "", false},
	} {
		t.Setenv("CX_TURNS", c.turns)
		if err := s.codexForkHolds(ctx, id, c.tail); c.ok && err != nil || !c.ok && !errors.Is(err, errForkMade) {
			t.Errorf("stdio %s, tail %q: %v", c.turns, c.tail, err)
		}
	}
	t.Setenv("CODEX_HOME", t.TempDir()) // no daemon at all
	t.Setenv("CX_TURNS", `{"data":[{"id":"t2"}]}`)
	if err := s.codexForkHolds(ctx, id, "t2"); err != nil {
		t.Fatalf("no daemon: %v", err)
	}

	// Each stdio server was asked for the fork's turns, and nothing else.
	b, _ := os.ReadFile(asked)
	n := 0
	for _, l := range strings.Split(string(b), "\n") {
		if !strings.Contains(l, `"id":2`) {
			continue
		}
		n++
		if !strings.Contains(l, `"method":"thread/turns/list"`) || !strings.Contains(l, `"threadId":"`+id+`"`) {
			t.Fatalf("stdio asked %s", l)
		}
	}
	if n != 5 {
		t.Fatalf("%d stdio requests, want 5:\n%s", n, b)
	}
}
