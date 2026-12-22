package calico

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// holdOpen starts a process that keeps paths open, like a standalone Codex
// keeps its rollout and thread-writer lock.
func holdOpen(t *testing.T, paths ...string) int {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		cmd.ExtraFiles = append(cmd.ExtraFiles, f)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	return cmd.Process.Pid
}

// Two standalone Codex terminals in one folder, same first prompt, same thread
// name, no agent_session, after a Hub restart: each pane gets the thread its
// own process holds, even over an earlier wrong guess. A pane holding none of
// the same-named threads (lsof failed, an old --remote) is not sure enough to
// close; a uniquely named thread still is.
func TestSameNamedCodexThreadsFollowHeldRollout(t *testing.T) {
	resetClaimedForTest(t)
	resetTitlesForTest(t)
	codexHeld.Lock()
	codexHeld.m = map[string][2]string{}
	codexHeld.Unlock()

	pids := map[string]int{}
	agent := func(pane string) map[string]any {
		return map[string]any{"name": pane[:2], "pane_id": pane, "agent": "codex", "agent_status": "idle",
			"terminal_title_stripped": "QAFirstTurn | dev", "agent_session": nil}
	}
	sp, _ := newFakeHerdrSuper(t, func(method string, params map[string]any) (any, *HerdrError, bool) {
		switch method {
		case "agent.list":
			return map[string]any{"agents": []map[string]any{agent("w1:p1"), agent("w2:p1")}}, nil, false
		case "pane.list":
			return map[string]any{"panes": []map[string]any{{"pane_id": "w1:p1"}, {"pane_id": "w2:p1"}}}, nil, false
		case "pane.process_info":
			pane, _ := params["pane_id"].(string)
			return map[string]any{"process_info": map[string]any{"pane_id": pane,
				"foreground_processes": []map[string]any{{"pid": pids[pane], "name": "codex"}}}}, nil, false
		}
		return map[string]any{}, nil, false
	})
	srv := sp.s
	root := srv.home
	t.Setenv("CODEX_HOME", root)
	if err := os.MkdirAll(filepath.Join(root, "thread-writer-locks"), 0o755); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	id1 := "11111111-1111-4111-8111-111111111111"
	id2 := "22222222-2222-4222-8222-222222222222"
	solo := "33333333-3333-4333-8333-333333333333"
	p1 := writeCodexRolloutWithPrompt(t, root, id1, root, now, now, "QAFirstTurn", nil)
	p2 := writeCodexRolloutWithPrompt(t, root, id2, root, now.Add(time.Second), now.Add(time.Second), "QAFirstTurn", nil)
	lock2 := filepath.Join(root, "thread-writer-locks", id2+".lock")
	if err := os.WriteFile(lock2, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var idx []byte
	for id, name := range map[string]string{id1: "QAFirstTurn", id2: "QAFirstTurn", solo: "Solo"} {
		b, _ := json.Marshal(map[string]string{"id": id, "thread_name": name})
		idx = append(append(idx, b...), '\n')
	}
	if err := os.WriteFile(filepath.Join(root, "session_index.jsonl"), idx, 0o600); err != nil {
		t.Fatal(err)
	}
	pids["w1:p1"] = holdOpen(t, p1)    // rollout open
	pids["w2:p1"] = holdOpen(t, lock2) // writer lock open
	pids["w3:p1"] = holdOpen(t)        // --remote: nothing local

	if srv.codexSessionUnsure("w1:p1", id1) || !srv.codexSessionUnsure("w3:p1", id2) || srv.codexSessionUnsure("w3:p1", solo) {
		t.Fatal("unsure: want held thread sure, unheld same-named thread unsure, unique name sure")
	}

	claimTranscript(p2, "w1:p1") // an earlier guess gave w1 its sibling's thread
	ls := srv.localSessions(context.Background())
	if ls["w1:p1"].Session != id1 || ls["w2:p1"].Session != id2 {
		t.Fatalf("sessions w1=%q w2=%q, want %q %q", ls["w1:p1"].Session, ls["w2:p1"].Session, id1, id2)
	}
	codexHeld.Lock()
	_, kept := codexHeld.m["w3:p1"]
	codexHeld.Unlock()
	if kept {
		t.Fatal("a closed pane's held thread was kept")
	}
}
