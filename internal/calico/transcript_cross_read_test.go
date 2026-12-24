package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func writeCodexRolloutWithPrompt(t *testing.T, root, id, cwd string, born, mod time.Time, userPrompt string, extraMeta map[string]any) string {
	t.Helper()
	payload := map[string]any{
		"id":        id,
		"cwd":       cwd,
		"timestamp": born.UTC().Format(time.RFC3339Nano),
	}
	for k, v := range extraMeta {
		payload[k] = v
	}
	day := born.UTC()
	dir := filepath.Join(root, "sessions", day.Format("2006"), day.Format("01"), day.Format("02"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "rollout-"+born.UTC().Format("2006-01-02T15-04-05")+"-"+id+".jsonl")
	lines := []any{
		map[string]any{
			"timestamp": born.UTC().Format(time.RFC3339Nano),
			"type":      "session_meta",
			"payload":   payload,
		},
	}
	if userPrompt != "" {
		// Harness noise before real user message (mirrors real Codex rollouts).
		lines = append(lines,
			map[string]any{
				"type": "response_item",
				"payload": map[string]any{
					"type":    "message",
					"role":    "user",
					"content": []map[string]any{{"type": "input_text", "text": "# AGENTS.md instructions"}},
				},
			},
			map[string]any{
				"type": "response_item",
				"payload": map[string]any{
					"type":    "message",
					"role":    "user",
					"content": []map[string]any{{"type": "input_text", "text": userPrompt}},
				},
			},
		)
	}
	var b strings.Builder
	for _, item := range lines {
		raw, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mod, mod); err != nil {
		t.Fatal(err)
	}
	return p
}

func writeAgySessionLine(t *testing.T, brain, id string, createdAt time.Time, content string, mod time.Time) string {
	t.Helper()
	line, err := json.Marshal(map[string]any{
		"step_index": 0,
		"type":       "USER_INPUT",
		"source":     "USER_EXPLICIT",
		"created_at": createdAt.UTC().Format(time.RFC3339),
		"content":    "<USER_REQUEST>\n" + content + "\n</USER_REQUEST>",
	})
	if err != nil {
		t.Fatal(err)
	}
	p := writeAgyTranscript(t, brain, id, string(line))
	if !mod.IsZero() {
		_ = os.Chtimes(p, mod, mod)
		_ = os.Chtimes(filepath.Join(brain, id), mod, mod)
	}
	return p
}

func TestSequentialSameCwdNeverCrossReadsOldSession(t *testing.T) {
	t.Run("agy_strict_birth_and_full_transcript_and_mtime_drift", func(t *testing.T) {
		resetClaimedForTest(t)
		resetHistoryForTest(t)
		forgetAgyIndex()
		t.Cleanup(forgetAgyIndex)

		home := t.TempDir()
		cliRoot := filepath.Join(home, ".gemini", "antigravity-cli")
		brain := filepath.Join(cliRoot, "brain")
		cwd := filepath.Join(home, "same-repo")
		if err := os.MkdirAll(cwd, 0o755); err != nil {
			t.Fatal(err)
		}

		// Anchor to a clean whole second + 700ms so we also exercise RFC3339
		// whole-second truncation handling on Worker 2's launch second.
		base := time.Now().UTC().Truncate(time.Second)
		t1Start := base.Add(-5 * time.Second)
		t1Born := base.Add(-4 * time.Second)
		t2Start := base.Add(700 * time.Millisecond)
		t2Born := base // same whole second as t2Start, truncated by RFC3339

		id1 := "11111111-aaaa-4bbb-8ccc-111111111111"
		id2 := "22222222-aaaa-4bbb-8ccc-222222222222"

		initFullAgySummaryDB(t, cliRoot, []struct {
			id, title, preview, uri, status, agentName, parentID string
			depth, killed                                        int
		}{
			{id1, "First", "First", "file://" + cwd, "CASCADE_RUN_STATUS_IDLE", "", "", 0, 0},
			{id2, "Second", "Second", "file://" + cwd, "CASCADE_RUN_STATUS_RUNNING", "", "", 0, 0},
		})

		// Worker 1's transcript was born 4s earlier, but its mtime drifted into
		// the future (after Worker 2 started).
		p1 := writeAgySessionLine(t, brain, id1, t1Born, "Analyze database schema\n\nLocal collaboration notes for worker \"w1\" (thread chat:main):", base.Add(10*time.Second))

		h := &Herdr{named: map[string]string{"w1:p1": "w1", "w2:p1": "w2"}, names: map[string]string{}}
		srv := &Server{
			home:  home,
			herdr: h,
			started: map[string]time.Time{
				"w1:p1": t1Start,
				"w2:p1": t2Start,
			},
			panePrompts: map[string]string{
				"w1:p1": "Analyze database schema",
				"w2:p1": "Refactor cache layer",
			},
		}
		sp := &Super{
			s: srv,
			st: &State{
				Workers: map[string]*Worker{
					"w1": {Name: "w1", Kind: "agy", PaneID: "w1:p1", Cwd: cwd, Task: "Analyze database schema", CreatedAt: t1Start, Session: id1},
					"w2": {Name: "w2", Kind: "agy", PaneID: "w2:p1", Cwd: cwd, Task: "Refactor cache layer", CreatedAt: t2Start},
				},
				Threads: map[string]*Thread{},
			},
			workerRuntime: workerRuntime{
				transcripts: map[string]*transcript{},
			},
		}
		srv.sup = sp

		// Even before w1 is in claimed.m (e.g. right after a hub restart), w2
		// MUST NOT claim w1's transcript before w2's own transcript lands.
		if got := srv.guessAgy(brain, "w2:p1", cwd); got != "" {
			t.Fatalf("w2 stole older session %q before its own transcript landed (p1=%q)", got, p1)
		}

		// Now w2's transcript lands with a truncated transcript.jsonl (missing
		// the footer) and a complete transcript_full.jsonl next to it, born in
		// the same RFC3339 whole second as t2Start.
		truncLine, _ := json.Marshal(map[string]any{
			"step_index": 0,
			"type":       "USER_INPUT",
			"source":     "USER_EXPLICIT",
			"created_at": t2Born.Format(time.RFC3339),
			"content":    "<USER_REQUEST>\nRefactor cache layer ... <truncated 2048 bytes>",
		})
		p2 := writeAgyTranscript(t, brain, id2, string(truncLine))
		fullLine, _ := json.Marshal(map[string]any{
			"step_index": 0,
			"type":       "USER_INPUT",
			"source":     "USER_EXPLICIT",
			"created_at": t2Born.Format(time.RFC3339),
			"content":    "<USER_REQUEST>\nRefactor cache layer\n\nLocal collaboration notes for worker \"w2\" (thread chat:main):\n</USER_REQUEST>",
		})
		fullPath := strings.TrimSuffix(p2, "transcript.jsonl") + "transcript_full.jsonl"
		if err := os.WriteFile(fullPath, append(fullLine, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		forgetAgyIndex()

		if got := srv.guessAgy(brain, "w2:p1", cwd); got != p2 {
			t.Fatalf("w2 after landing got %q, want %q", got, p2)
		}
	})

	t.Run("codex_strict_birth_and_claimed_and_mtime_drift", func(t *testing.T) {
		resetClaimedForTest(t)
		resetHistoryForTest(t)

		root := t.TempDir()
		cwd := filepath.Join(root, "same-repo")
		if err := os.MkdirAll(cwd, 0o755); err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		id1 := "11111111-2222-4333-8444-111111111111"
		id2 := "22222222-2222-4333-8444-222222222222"

		// Worker 1's rollout born 2s before Worker 2 starts, with future mtime drift.
		p1 := writeCodexRolloutWithPrompt(t, root, id1, cwd, now.Add(-2*time.Second), now.Add(5*time.Second),
			"Audit metrics pipeline\n\nLocal collaboration notes for worker \"w1\" (thread chat:main):", nil)

		srv := &Server{
			started: map[string]time.Time{
				"w1:p1": now.Add(-3 * time.Second),
				"w2:p1": now,
			},
			panePrompts: map[string]string{
				"w2:p1": "Implement health endpoint",
			},
		}
		// Before w2's rollout exists, w2 MUST return empty (not steal p1).
		if got := srv.guessCodex(root, "w2:p1", cwd); got != "" {
			t.Fatalf("w2 stole older codex rollout %q (p1=%q)", got, p1)
		}
		// Even a header-only rollout for w2 (no prompt line yet) waits rather
		// than risking a premature wrong bind.
		p2HeaderOnly := writeCodexRolloutWithPrompt(t, root, id2, cwd, now.Add(1*time.Second), now.Add(1*time.Second), "", nil)
		if got := srv.guessCodex(root, "w2:p1", cwd); got != "" {
			t.Fatalf("w2 prematurely claimed promptless rollout %q", got)
		}
		// Once the prompt line lands in w2's rollout, w2 claims p2 cleanly.
		p2 := writeCodexRolloutWithPrompt(t, root, id2, cwd, now.Add(1*time.Second), now.Add(2*time.Second),
			"Implement health endpoint\n\nLocal collaboration notes for worker \"w2\" (thread chat:main):", nil)
		if p2 != p2HeaderOnly {
			t.Fatalf("expected same rollout path: %q vs %q", p2, p2HeaderOnly)
		}
		if got := srv.guessCodex(root, "w2:p1", cwd); got != p2 {
			t.Fatalf("w2 after prompt landed got %q, want %q", got, p2)
		}
	})

	t.Run("claude_strict_birth_and_claimed_and_mtime_drift", func(t *testing.T) {
		resetClaimedForTest(t)
		resetHistoryForTest(t)

		root := t.TempDir()
		cwd := filepath.Join(root, "same-repo")
		if err := os.MkdirAll(cwd, 0o755); err != nil {
			t.Fatal(err)
		}
		slug := claudeProjectSlug(cwd)
		now := time.Now().UTC()
		id1 := "aaaaaaaa-1111-4222-8333-111111111111"
		id2 := "bbbbbbbb-1111-4222-8333-222222222222"

		// Worker 1 born 3s before Worker 2 starts, mtime drifted forward.
		p1 := writeClaudeSession(t, root, slug, id1+".jsonl",
			claudeMainLines(id1, cwd, now.Add(-3*time.Second), "Check billing flow"), now.Add(5*time.Second))

		srv := &Server{
			started: map[string]time.Time{
				"w2:p1": now,
			},
			panePrompts: map[string]string{
				"w2:p1": "Fix dark mode border",
			},
		}
		if got := srv.guessClaude(root, "w2:p1", cwd); got != "" {
			t.Fatalf("w2 stole older claude session %q (p1=%q)", got, p1)
		}

		p2 := writeClaudeSession(t, root, slug, id2+".jsonl",
			claudeMainLines(id2, cwd, now.Add(1*time.Second), "Fix dark mode border"), now.Add(1*time.Second))
		if got := srv.guessClaude(root, "w2:p1", cwd); got != p2 {
			t.Fatalf("w2 after landing got %q, want %q", got, p2)
		}
	})
}

func TestConcurrentSameCwdSameSecondDisambiguatesByPromptAndExclusiveClaim(t *testing.T) {
	sharedPreamble := strings.Repeat("Follow the repository style guide and keep diffs minimal. ", 4)
	promptA := sharedPreamble + "Task Alpha: audit authentication middleware."
	promptB := sharedPreamble + "Task Beta: optimize SQL query pagination."

	t.Run("agy_same_second_concurrent_no_footer", func(t *testing.T) {
		resetClaimedForTest(t)
		forgetAgyIndex()
		t.Cleanup(forgetAgyIndex)

		home := t.TempDir()
		cliRoot := filepath.Join(home, ".gemini", "antigravity-cli")
		brain := filepath.Join(cliRoot, "brain")
		cwd := filepath.Join(home, "repo")
		if err := os.MkdirAll(cwd, 0o755); err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC().Truncate(time.Second)
		idA := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		idB := "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
		initFullAgySummaryDB(t, cliRoot, []struct {
			id, title, preview, uri, status, agentName, parentID string
			depth, killed                                        int
		}{
			{idA, "Alpha", "Alpha", "file://" + cwd, "CASCADE_RUN_STATUS_RUNNING", "", "", 0, 0},
			{idB, "Beta", "Beta", "file://" + cwd, "CASCADE_RUN_STATUS_RUNNING", "", "", 0, 0},
		})
		// Both created in the exact same second with NO Calico worker footer.
		logA := writeAgySessionLine(t, brain, idA, now, promptA, now)
		logB := writeAgySessionLine(t, brain, idB, now, promptB, now)

		srv := &Server{
			home: home,
			started: map[string]time.Time{
				"w1:p1": now,
				"w2:p1": now,
			},
			panePrompts: map[string]string{
				"w1:p1": promptA,
				"w2:p1": promptB,
			},
		}
		// Poll in reverse order (w2 first): each MUST bind to its own prompt.
		if got := srv.guessAgy(brain, "w2:p1", cwd); got != logB {
			t.Fatalf("w2 got %q, want %q", got, logB)
		}
		if got := srv.guessAgy(brain, "w1:p1", cwd); got != logA {
			t.Fatalf("w1 got %q, want %q", got, logA)
		}
	})

	t.Run("codex_same_second_concurrent_and_subagent_excluded", func(t *testing.T) {
		resetClaimedForTest(t)

		root := t.TempDir()
		cwd := filepath.Join(root, "repo")
		if err := os.MkdirAll(cwd, 0o755); err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		idA := "11111111-aaaa-4aaa-8aaa-111111111111"
		idB := "22222222-bbbb-4bbb-8bbb-222222222222"
		idSub := "33333333-cccc-4ccc-8ccc-333333333333"

		// Subagent rollout born at the exact same timestamp must be excluded.
		writeCodexRolloutWithPrompt(t, root, idSub, cwd, now, now, promptB, map[string]any{
			"source": map[string]any{"subagent": "worker"},
		})
		logA := writeCodexRolloutWithPrompt(t, root, idA, cwd, now, now, promptA, nil)

		srv := &Server{
			started: map[string]time.Time{
				"w1:p1": now,
				"w2:p1": now,
			},
			panePrompts: map[string]string{
				"w1:p1": promptA,
				"w2:p1": promptB,
			},
		}
		// Before logB lands, w2 MUST NOT steal logA or idSub.
		if got := srv.guessCodex(root, "w2:p1", cwd); got != "" {
			t.Fatalf("w2 before logB landed got %q, want empty", got)
		}
		logB := writeCodexRolloutWithPrompt(t, root, idB, cwd, now, now, promptB, nil)
		if got := srv.guessCodex(root, "w2:p1", cwd); got != logB {
			t.Fatalf("w2 got %q, want %q", got, logB)
		}
		if got := srv.guessCodex(root, "w1:p1", cwd); got != logA {
			t.Fatalf("w1 got %q, want %q", got, logA)
		}
	})

	t.Run("claude_same_second_concurrent_disambiguates_and_exclusive", func(t *testing.T) {
		resetClaimedForTest(t)

		root := t.TempDir()
		cwd := filepath.Join(root, "repo")
		if err := os.MkdirAll(cwd, 0o755); err != nil {
			t.Fatal(err)
		}
		slug := claudeProjectSlug(cwd)
		now := time.Now().UTC()
		idA := "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa"
		idB := "bbbbbbbb-2222-4222-8222-bbbbbbbbbbbb"

		logA := writeClaudeSession(t, root, slug, idA+".jsonl", claudeMainLines(idA, cwd, now, promptA), now)
		logB := writeClaudeSession(t, root, slug, idB+".jsonl", claudeMainLines(idB, cwd, now, promptB), now)

		srv := &Server{
			started: map[string]time.Time{
				"w1:p1": now,
				"w2:p1": now,
			},
			panePrompts: map[string]string{
				"w1:p1": promptA,
				"w2:p1": promptB,
			},
		}
		if got := srv.guessClaude(root, "w2:p1", cwd); got != logB {
			t.Fatalf("w2 got %q, want %q", got, logB)
		}
		if got := srv.guessClaude(root, "w1:p1", cwd); got != logA {
			t.Fatalf("w1 got %q, want %q", got, logA)
		}
	})
}

func TestResumePreservesOldSessionAcrossAllEngines(t *testing.T) {
	resetClaimedForTest(t)
	resetHistoryForTest(t)
	forgetAgyIndex()
	t.Cleanup(forgetAgyIndex)

	home := t.TempDir()
	cwd := filepath.Join(home, "repo")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	codexRoot := filepath.Join(home, ".codex")
	claudeRoot := filepath.Join(home, ".claude")
	agyRoot := filepath.Join(home, ".gemini", "antigravity-cli")
	agyBrain := filepath.Join(agyRoot, "brain")
	t.Setenv("CODEX_HOME", codexRoot)
	t.Setenv("CLAUDE_CONFIG_DIR", claudeRoot)

	oldAt := time.Now().UTC().Add(-48 * time.Hour)
	now := time.Now().UTC()

	oldClaudeID := "11111111-1111-4111-8111-111111111111"
	oldCodexID := "22222222-2222-4222-8222-222222222222"
	oldAgyID := "33333333-3333-4333-8333-333333333333"

	oldClaudePath := writeClaudeSession(t, claudeRoot, claudeProjectSlug(cwd), oldClaudeID+".jsonl",
		claudeMainLines(oldClaudeID, cwd, oldAt, "Original claude task"), oldAt)
	oldCodexPath := writeCodexRolloutWithPrompt(t, codexRoot, oldCodexID, cwd, oldAt, oldAt, "Original codex task", nil)
	initFullAgySummaryDB(t, agyRoot, []struct {
		id, title, preview, uri, status, agentName, parentID string
		depth, killed                                        int
	}{
		{oldAgyID, "Old Agy", "Old Agy", "file://" + cwd, "CASCADE_RUN_STATUS_IDLE", "", "", 0, 0},
	})
	oldAgyPath := writeAgySessionLine(t, agyBrain, oldAgyID, oldAt, "Original agy task", oldAt)

	srv := &Server{home: home}
	// Simulate previously retired/archived sessions before --resume.
	srv.excludeSession("claude", oldClaudeID)
	srv.excludeSession("codex", oldCodexID)
	srv.excludeSession("agy", oldAgyID)

	// Prepare resumed launches (sets explicit session binding and un-excludes for that pane).
	srv.preparePaneLaunch(context.Background(), "", "claude", "w1:p1", "wk-cl", cwd, "", []string{"--resume", oldClaudeID})
	srv.preparePaneLaunch(context.Background(), "", "codex", "w2:p1", "wk-cx", cwd, "", []string{"resume", oldCodexID})
	srv.preparePaneLaunch(context.Background(), "", "agy", "w3:p1", "wk-ag", cwd, "", []string{"--conversation", oldAgyID})

	// Resumed panes MUST resolve their 48h-old transcripts directly.
	if p, _ := srv.findTranscript("claude", "", "", "w1:p1", cwd); p != oldClaudePath {
		t.Fatalf("resumed claude = %q, want %q", p, oldClaudePath)
	}
	if p, _ := srv.findTranscript("codex", "", "", "w2:p1", cwd); p != oldCodexPath {
		t.Fatalf("resumed codex = %q, want %q", p, oldCodexPath)
	}
	if p, _ := srv.findTranscript("agy", "", "", "w3:p1", cwd); p != oldAgyPath {
		t.Fatalf("resumed agy = %q, want %q", p, oldAgyPath)
	}

	// Missing explicit session ID MUST return empty rather than falling through to guessing.
	freshAgyID := "44444444-4444-4444-8444-444444444444"
	writeAgySessionLine(t, agyBrain, freshAgyID, now.Add(2*time.Second), "Fresh agy", now.Add(2*time.Second))
	srv.preparePaneLaunch(context.Background(), "", "agy", "w4:p1", "wk-missing", cwd, "", []string{"--conversation", "99999999-9999-4999-8999-999999999999"})
	if p, _ := srv.findTranscript("agy", "", "", "w4:p1", cwd); p != "" {
		t.Fatalf("missing explicit agy session fell through to %q, want empty", p)
	}
	if p, _ := srv.findTranscript("agy", "id", "99999999-9999-4999-8999-999999999999", "w4:p1", cwd); p != "" {
		t.Fatalf("explicit value agy miss fell through to %q, want empty", p)
	}

	// Brand-new non-resume workers in the same cwd MUST NOT steal any resumed session.
	srv.preparePaneLaunch(context.Background(), "", "claude", "w5:p1", "wk-new-cl", cwd, "Brand new task", nil)
	srv.preparePaneLaunch(context.Background(), "", "codex", "w6:p1", "wk-new-cx", cwd, "Brand new task", nil)
	srv.preparePaneLaunch(context.Background(), "", "agy", "w7:p1", "wk-new-ag", cwd, "Brand new task", nil)
	if p, _ := srv.findTranscript("claude", "", "", "w5:p1", cwd); p != "" {
		t.Fatalf("fresh claude stole %q", p)
	}
	if p, _ := srv.findTranscript("codex", "", "", "w6:p1", cwd); p != "" {
		t.Fatalf("fresh codex stole %q", p)
	}
	if p, _ := srv.findTranscript("agy", "", "", "w7:p1", cwd); p != "" {
		t.Fatalf("fresh agy stole %q", p)
	}
}

func TestClaudeFreshLaunchInjectsExplicitSessionID(t *testing.T) {
	resetClaimedForTest(t)

	root := t.TempDir()
	claudeRoot := filepath.Join(root, ".claude")
	cwd := filepath.Join(root, "repo")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", claudeRoot)

	var mu sync.Mutex
	var startedArgs [][]string
	wsSeq := 0
	h := &Herdr{
		local: &Machine{
			ID: "", Name: "hub", Local: true, Online: true,
			conn: &herdrConn{dial: func(ctx context.Context) (net.Conn, error) {
				c1, c2 := net.Pipe()
				go func() {
					defer c2.Close()
					sc := bufio.NewScanner(c2)
					for sc.Scan() {
						var req struct {
							ID     string         `json:"id"`
							Method string         `json:"method"`
							Params map[string]any `json:"params"`
						}
						if json.Unmarshal(sc.Bytes(), &req) != nil {
							return
						}
						var res any
						switch req.Method {
						case "workspace.create":
							mu.Lock()
							wsSeq++
							w := "w" + itoa(wsSeq)
							mu.Unlock()
							res = map[string]any{
								"workspace": map[string]any{"workspace_id": w},
								"root_pane": map[string]any{"pane_id": w + ":p1"},
							}
						case "agent.start":
							var args []string
							if raw, ok := req.Params["args"].([]any); ok {
								for _, item := range raw {
									if s, ok := item.(string); ok {
										args = append(args, s)
									}
								}
							}
							mu.Lock()
							startedArgs = append(startedArgs, args)
							mu.Unlock()
							res = map[string]any{"ok": true}
						}
						b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
						c2.Write(append(b, '\n'))
					}
				}()
				return c1, nil
			}},
		},
		remote: map[string]*Machine{},
		names:  map[string]string{},
		named:  map[string]string{},
		runs:   map[string][2]string{},
		asks:   map[string]askCheck{},
	}

	srv := &Server{
		home:         root,
		herdr:        h,
		engineLookup: func(bin string) string { return "/usr/bin/" + bin },
	}
	// Put a dummy claude binary on PATH so agentMissing succeeds cleanly.
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	claudeBin := filepath.Join(binDir, "claude")
	if err := writeExecFile(claudeBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))

	// 1) Fresh Claude launch injects --session-id <uuid> and pins pane to it.
	pane1, _, err := srv.startAgentWithPrompt(context.Background(), "", "claude", "cl-1", cwd, "cl-1", nil, "First task")
	if err != nil {
		t.Fatalf("startAgentWithPrompt(fresh claude): %v", err)
	}
	mu.Lock()
	args1 := append([]string(nil), startedArgs[0]...)
	mu.Unlock()
	sid1 := claudeSessionArg(args1)
	if !slices.Contains(args1, "--session-id") || !uuidPrefixRe.MatchString(sid1) {
		t.Fatalf("fresh claude args missing valid --session-id UUID: %v", args1)
	}

	// Another Claude session written in the same cwd at the same moment MUST NOT be stolen by pane1.
	now := time.Now().UTC()
	otherID := "99999999-9999-4999-8999-999999999999"
	writeClaudeSession(t, claudeRoot, claudeProjectSlug(cwd), otherID+".jsonl", claudeMainLines(otherID, cwd, now, "First task"), now)
	if got, _ := srv.findTranscript("claude", "", "", pane1, cwd); got != "" {
		t.Fatalf("pane1 bound to %q before its explicit --session-id %q landed", got, sid1)
	}
	// Once <sid1>.jsonl lands, pane1 resolves it deterministically.
	ownPath := writeClaudeSession(t, claudeRoot, claudeProjectSlug(cwd), sid1+".jsonl", claudeMainLines(sid1, cwd, now, "First task"), now)
	if got, _ := srv.findTranscript("claude", "", "", pane1, cwd); got != ownPath {
		t.Fatalf("pane1 got %q, want %q", got, ownPath)
	}

	// 2) Resumed Claude launch MUST NOT inject --session-id.
	resumeID := "55555555-5555-4555-8555-555555555555"
	_, _, err = srv.startAgentWithPrompt(context.Background(), "", "claude", "cl-2", cwd, "cl-2", []string{"--resume", resumeID}, "")
	if err != nil {
		t.Fatalf("startAgentWithPrompt(resume claude): %v", err)
	}
	mu.Lock()
	args2 := append([]string(nil), startedArgs[1]...)
	mu.Unlock()
	if slices.Contains(args2, "--session-id") || !slices.Contains(args2, "--resume") || !slices.Contains(args2, resumeID) {
		t.Fatalf("resumed claude args wrong: %v", args2)
	}
}

func TestRemoteNodePaneContextSyncProtectsMacWorkers(t *testing.T) {
	resetClaimedForTest(t)
	resetHistoryForTest(t)

	macHome := t.TempDir()
	codexRoot := filepath.Join(macHome, ".codex")
	cwd := filepath.Join(macHome, "proj")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", codexRoot)

	// Remote node ("mac") server with s.sup == nil (exact calico node setup).
	var nodeHerdrMu sync.Mutex
	nodeAgents := []map[string]any{}
	nodeHerdr := &Herdr{
		local: &Machine{
			ID: "", Name: "mac", Local: true, Online: true,
			conn: &herdrConn{dial: func(ctx context.Context) (net.Conn, error) {
				c1, c2 := net.Pipe()
				go func() {
					defer c2.Close()
					sc := bufio.NewScanner(c2)
					for sc.Scan() {
						var req struct {
							ID     string         `json:"id"`
							Method string         `json:"method"`
							Params map[string]any `json:"params"`
						}
						if json.Unmarshal(sc.Bytes(), &req) != nil {
							return
						}
						var res any
						nodeHerdrMu.Lock()
						switch req.Method {
						case "agent.list":
							res = map[string]any{"agents": nodeAgents}
						case "pane.list":
							var ps []map[string]any
							for _, a := range nodeAgents {
								ps = append(ps, map[string]any{"pane_id": a["pane_id"]})
							}
							res = map[string]any{"panes": ps}
						case "agent.get":
							target, _ := req.Params["target"].(string)
							for _, a := range nodeAgents {
								if a["pane_id"] == target || a["name"] == target {
									res = map[string]any{"agent": a}
									break
								}
							}
						case "pane.read":
							res = map[string]any{"read": map[string]any{"text": "fallback screen\n"}}
						}
						nodeHerdrMu.Unlock()
						b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
						c2.Write(append(b, '\n'))
					}
				}()
				return c1, nil
			}},
		},
		remote: map[string]*Machine{},
		names:  map[string]string{},
		named:  map[string]string{},
		runs:   map[string][2]string{},
		asks:   map[string]askCheck{},
	}
	macSrv := &Server{herdr: nodeHerdr, home: macHome, node: true}
	nodeTS := httptest.NewServer(macSrv.NodeRoutes())
	defer nodeTS.Close()

	// Route "http://node/..." straight to nodeTS (mimicking hub's yamux client).
	nodeClient := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			u := *req.URL
			u.Scheme = "http"
			u.Host = strings.TrimPrefix(nodeTS.URL, "http://")
			r2 := req.Clone(req.Context())
			r2.URL = &u
			r2.RequestURI = ""
			return http.DefaultTransport.RoundTrip(r2)
		}),
	}

	// Hub server knows an older worker "mac-old" already owns oldSess on mac.
	oldSess := "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa"
	oldBorn := time.Now().UTC().Add(-5 * time.Second)
	writeCodexRolloutWithPrompt(t, codexRoot, oldSess, cwd, oldBorn, time.Now().UTC().Add(5*time.Second),
		"Old mac task\n\nLocal collaboration notes for worker \"mac-old\" (thread chat:main):", nil)

	hubHerdr := &Herdr{
		local: &Machine{ID: "", Name: "hub", Local: true, Online: true},
		remote: map[string]*Machine{
			"mac": {ID: "mac", Name: "mac", Home: macHome, Online: true, client: nodeClient},
		},
		names: map[string]string{}, named: map[string]string{}, runs: map[string][2]string{}, asks: map[string]askCheck{},
	}
	hubSrv := &Server{herdr: hubHerdr, home: t.TempDir()}
	hubSup := &Super{
		s: hubSrv,
		st: &State{
			Workers: map[string]*Worker{
				"mac-old": {Name: "mac-old", Kind: "codex", Machine: "mac", Cwd: cwd, Session: oldSess, Ended: true},
			},
			Threads: map[string]*Thread{},
		},
		workerRuntime: workerRuntime{
			transcripts: map[string]*transcript{},
		},
	}
	hubSrv.sup = hubSup

	// Hub prepares two concurrent fresh workers on Mac in the same cwd.
	hubSrv.preparePaneLaunch(context.Background(), "mac", "codex", "w1:p1@mac", "mac-w1", cwd, "Mac task one", nil)
	hubSrv.preparePaneLaunch(context.Background(), "mac", "codex", "w2:p1@mac", "mac-w2", cwd, "Mac task two", nil)

	// Verify Mac node received local startedAt, worker names, prompts, and excluded oldSess.
	if _, known := macSrv.startedAt("w1:p1"); !known {
		t.Fatal("mac node missing local startedAt for w1:p1 after sync")
	}
	if _, known := macSrv.startedAt("w2:p1"); !known {
		t.Fatal("mac node missing local startedAt for w2:p1 after sync")
	}

	// Before new rollouts land, neither Mac worker can steal oldSess.
	if got := macSrv.guessCodex(codexRoot, "w1:p1", cwd); got != "" {
		t.Fatalf("mac w1 stole old rollout %q", got)
	}
	if got := macSrv.guessCodex(codexRoot, "w2:p1", cwd); got != "" {
		t.Fatalf("mac w2 stole old rollout %q", got)
	}

	// Both Mac workers write their rollouts in the exact same second with assistant replies.
	bornNow := time.Now().UTC().Add(1 * time.Second)
	id1 := "11111111-aaaa-4aaa-8aaa-111111111111"
	id2 := "22222222-bbbb-4bbb-8bbb-222222222222"
	p1 := writeCodexRolloutWithPrompt(t, codexRoot, id1, cwd, bornNow, bornNow,
		"Mac task one\n\nLocal collaboration notes for worker \"mac-w1\" (thread chat:main):", nil)
	p2 := writeCodexRolloutWithPrompt(t, codexRoot, id2, cwd, bornNow, bornNow,
		"Mac task two\n\nLocal collaboration notes for worker \"mac-w2\" (thread chat:main):", nil)
	appendAssistant := func(path, reply string) {
		line, _ := json.Marshal(map[string]any{
			"type": "response_item",
			"payload": map[string]any{
				"type":    "message",
				"role":    "assistant",
				"content": []map[string]any{{"type": "output_text", "text": reply}},
			},
		})
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		f.Write(append(line, '\n'))
		f.Close()
	}
	appendAssistant(p1, "Reply from Mac Worker 1")
	appendAssistant(p2, "Reply from Mac Worker 2")

	nodeHerdrMu.Lock()
	nodeAgents = []map[string]any{
		{"name": "mac-w2", "pane_id": "w2:p1", "agent": "codex", "agent_status": "done", "cwd": cwd, "agent_session": nil},
		{"name": "mac-w1", "pane_id": "w1:p1", "agent": "codex", "agent_status": "done", "cwd": cwd, "agent_session": nil},
	}
	nodeHerdrMu.Unlock()

	// Mac localSessions (even with w2 listed before w1) must pair each pane cleanly.
	ls := macSrv.localSessions(context.Background())
	if ls["w1:p1"].Session != id1 || ls["w2:p1"].Session != id2 {
		t.Fatalf("mac localSessions cross-read: w1=%q (want %q), w2=%q (want %q)", ls["w1:p1"].Session, id1, ls["w2:p1"].Session, id2)
	}

	// Hub's lastAssistant against Mac node must return each worker's own Last message.
	last1 := hubSup.lastAssistant(context.Background(), &Worker{Name: "mac-w1", PaneID: "w1:p1@mac", Machine: "mac", Kind: "codex"})
	last2 := hubSup.lastAssistant(context.Background(), &Worker{Name: "mac-w2", PaneID: "w2:p1@mac", Machine: "mac", Kind: "codex"})
	if last1 != "Reply from Mac Worker 1" || last2 != "Reply from Mac Worker 2" {
		t.Fatalf("remote lastAssistant mismatch: w1=%q w2=%q", last1, last2)
	}
}

func TestReusedWorkerNameDoesNotReuseStaleTranscriptCache(t *testing.T) {
	resetClaimedForTest(t)
	resetHistoryForTest(t)

	root := t.TempDir()
	cwd := filepath.Join(root, "repo")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", root)

	t1 := time.Now().UTC().Add(-10 * time.Second)
	id1 := "11111111-1111-4111-8111-111111111111"
	p1 := writeCodexRolloutWithPrompt(t, root, id1, cwd, t1, t1,
		"First codex-1 task\n\nLocal collaboration notes for worker \"codex-1\" (thread chat:main):", nil)
	appendReply := func(path, reply string) {
		line, _ := json.Marshal(map[string]any{
			"type": "response_item",
			"payload": map[string]any{
				"type":    "message",
				"role":    "assistant",
				"content": []map[string]any{{"type": "output_text", "text": reply}},
			},
		})
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		f.Write(append(line, '\n'))
		f.Close()
	}
	appendReply(p1, "OLD LAST MESSAGE FROM STOPPED WORKER")

	h := &Herdr{
		local: &Machine{
			ID: "", Name: "hub", Local: true, Online: true,
			conn: &herdrConn{dial: func(ctx context.Context) (net.Conn, error) {
				c1, c2 := net.Pipe()
				go func() {
					defer c2.Close()
					sc := bufio.NewScanner(c2)
					for sc.Scan() {
						var req struct {
							ID     string `json:"id"`
							Method string `json:"method"`
						}
						if json.Unmarshal(sc.Bytes(), &req) != nil {
							return
						}
						var res any
						switch req.Method {
						case "agent.get":
							res = map[string]any{
								"agent": map[string]any{
									"name":          "codex-1",
									"pane_id":       "w1:p1",
									"agent":         "codex",
									"agent_status":  "done",
									"cwd":           cwd,
									"agent_session": nil,
								},
							}
						case "pane.read":
							res = map[string]any{"read": map[string]any{"text": "fresh screen output\n"}}
						}
						b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
						c2.Write(append(b, '\n'))
					}
				}()
				return c1, nil
			}},
		},
		remote: map[string]*Machine{},
		names:  map[string]string{"codex-1": "w1:p1"},
		named:  map[string]string{"w1:p1": "codex-1"},
		runs:   map[string][2]string{},
		asks:   map[string]askCheck{},
	}

	srv := &Server{
		home:    root,
		herdr:   h,
		started: map[string]time.Time{"w1:p1": t1.Add(-1 * time.Second)},
	}
	sp := &Super{
		s:  srv,
		st: &State{Workers: map[string]*Worker{}, Threads: map[string]*Thread{}},
		workerRuntime: workerRuntime{
			transcripts: map[string]*transcript{},
		},
	}
	srv.sup = sp

	// 1) First codex-1 populates sp.transcripts cache.
	w1 := &Worker{Name: "codex-1", PaneID: "w1:p1", Kind: "codex", Cwd: cwd, CreatedAt: t1}
	if got := sp.lastAssistant(context.Background(), w1); got != "OLD LAST MESSAGE FROM STOPPED WORKER" {
		t.Fatalf("w1 lastAssistant = %q, want OLD LAST MESSAGE FROM STOPPED WORKER", got)
	}

	// 2) Stop w1 and spawn a brand-new worker reusing BOTH name "codex-1" AND pane "w1:p1".
	sp.forgetWorkerTranscripts("codex-1")
	srv.excludeSession("codex", id1)
	srv.preparePaneLaunch(context.Background(), "", "codex", "w1:p1", "codex-1", cwd, "Second codex-1 task", nil)

	// Before the new rollout lands, lastAssistant MUST NOT return the old cached message.
	w2 := &Worker{Name: "codex-1", PaneID: "w1:p1", Kind: "codex", Cwd: cwd, CreatedAt: time.Now().UTC()}
	if got := sp.lastAssistant(context.Background(), w2); strings.Contains(got, "OLD LAST MESSAGE") {
		t.Fatalf("new codex-1 leaked old cached Last message: %q", got)
	}

	// Once the new rollout lands, lastAssistant reads ONLY the new rollout.
	t2 := time.Now().UTC().Add(1 * time.Second)
	id2 := "22222222-2222-4222-8222-222222222222"
	p2 := writeCodexRolloutWithPrompt(t, root, id2, cwd, t2, t2,
		"Second codex-1 task\n\nLocal collaboration notes for worker \"codex-1\" (thread chat:main):", nil)
	appendReply(p2, "NEW LAST MESSAGE FROM FRESH WORKER")
	if got := sp.lastAssistant(context.Background(), w2); got != "NEW LAST MESSAGE FROM FRESH WORKER" {
		t.Fatalf("new codex-1 lastAssistant = %q, want NEW LAST MESSAGE FROM FRESH WORKER", got)
	}

	// 3) Hub-side guard rejects assigning a session already owned by another worker.
	sp.mu.Lock()
	sp.st.Workers["other"] = &Worker{Name: "other", Kind: "codex", Machine: "mac", Session: "sess-taken", Ended: true}
	taken := sp.sessionOwnedByOtherWorkerLocked("mac", "codex", "sess-taken", "fresh-mac")
	free := sp.sessionOwnedByOtherWorkerLocked("mac", "codex", "sess-brand-new", "fresh-mac")
	sp.mu.Unlock()
	if !taken || free {
		t.Fatalf("sessionOwnedByOtherWorkerLocked: taken=%v (want true), free=%v (want false)", taken, free)
	}
}

func TestLocalSessionsProtectsExplicitPeerSessionAndTitleCollision(t *testing.T) {
	resetClaimedForTest(t)
	resetTitlesForTest(t)

	root := t.TempDir()
	cwd := filepath.Join(root, "repo")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", root)

	now := time.Now().UTC()
	peerID := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	peerRollout := writeCodexRolloutWithPrompt(t, root, peerID, cwd, now.Add(1*time.Second), now.Add(1*time.Second), "Peer task", nil)
	// Also put a shared thread title in session_index.jsonl pointing to peerID.
	idxLine, _ := json.Marshal(map[string]string{"id": peerID, "thread_name": "Shared Thread Title"})
	if err := os.WriteFile(filepath.Join(root, "session_index.jsonl"), append(idxLine, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	// agent.list lists unbound pane w2:p1 BEFORE explicit-session pane w1:p1,
	// and w2:p1 happens to display the same terminal title.
	h := &Herdr{
		local: &Machine{
			ID: "", Name: "node", Local: true, Online: true,
			conn: &herdrConn{dial: func(ctx context.Context) (net.Conn, error) {
				c1, c2 := net.Pipe()
				go func() {
					defer c2.Close()
					sc := bufio.NewScanner(c2)
					for sc.Scan() {
						var req struct {
							ID     string `json:"id"`
							Method string `json:"method"`
						}
						if json.Unmarshal(sc.Bytes(), &req) != nil {
							return
						}
						var res any
						switch req.Method {
						case "agent.list":
							res = map[string]any{
								"agents": []map[string]any{
									{
										"name":                    "w2",
										"pane_id":                 "w2:p1",
										"agent":                   "codex",
										"agent_status":            "working",
										"cwd":                     cwd,
										"terminal_title_stripped": "Shared Thread Title | dev",
										"agent_session":           nil,
									},
									{
										"name":          "w1",
										"pane_id":       "w1:p1",
										"agent":         "codex",
										"agent_status":  "idle",
										"cwd":           cwd,
										"agent_session": map[string]any{"kind": "path", "value": peerRollout},
									},
								},
							}
						case "pane.list":
							res = map[string]any{"panes": []map[string]any{{"pane_id": "w2:p1"}, {"pane_id": "w1:p1"}}}
						}
						b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
						c2.Write(append(b, '\n'))
					}
				}()
				return c1, nil
			}},
		},
		remote: map[string]*Machine{},
		names:  map[string]string{},
		named:  map[string]string{},
		runs:   map[string][2]string{},
		asks:   map[string]askCheck{},
	}

	srv := &Server{
		herdr: h,
		home:  root,
		started: map[string]time.Time{
			"w1:p1": now,
			"w2:p1": now,
		},
	}

	ls := srv.localSessions(context.Background())
	if ls["w1:p1"].Session != peerID {
		t.Fatalf("w1 session = %q, want %q", ls["w1:p1"].Session, peerID)
	}
	if ls["w2:p1"].Session != "" {
		t.Fatalf("w2 stole sibling explicit/title session %q, want empty", ls["w2:p1"].Session)
	}
}
