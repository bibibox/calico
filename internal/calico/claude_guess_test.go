package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeClaudeSession(t *testing.T, root, slug, filename string, lines []map[string]any, mod time.Time) string {
	t.Helper()
	dir := filepath.Join(root, "projects", slug)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, filename)
	var out []byte
	for _, item := range lines {
		b, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, b...)
		out = append(out, '\n')
	}
	if err := os.WriteFile(p, out, 0o600); err != nil {
		t.Fatal(err)
	}
	if !mod.IsZero() {
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func claudeMainLines(sid, cwd string, born time.Time, userPrompt string) []map[string]any {
	ts := born.UTC().Format(time.RFC3339Nano)
	lines := []map[string]any{
		{
			"type":      "queue-operation",
			"operation": "enqueue",
			"sessionId": sid,
			"timestamp": ts,
			"content":   userPrompt,
		},
		{
			"type":        "user",
			"sessionId":   sid,
			"cwd":         cwd,
			"isSidechain": false,
			"timestamp":   ts,
			"message": map[string]any{
				"role":    "user",
				"content": userPrompt,
			},
		},
	}
	return lines
}

func TestGuessClaudeMultiPaneSameDirAndExclusiveClaim(t *testing.T) {
	resetClaimedForTest(t)
	root := t.TempDir()
	realDir := filepath.Join(root, "work")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(root, "work-link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	slug := claudeProjectSlug(realDir)
	id1 := "11111111-1111-1111-1111-111111111111"
	id2 := "22222222-2222-2222-2222-222222222222"
	idOther := "33333333-3333-3333-3333-333333333333"

	p1 := writeClaudeSession(t, root, slug, id1+".jsonl", claudeMainLines(id1, realDir, now.Add(1*time.Second), "Inspect build"), now.Add(1*time.Second))
	p2 := writeClaudeSession(t, root, slug, id2+".jsonl", claudeMainLines(id2, realDir, now.Add(6*time.Second), "Run tests"), now.Add(6*time.Second))
	otherDir := filepath.Join(root, "other")
	writeClaudeSession(t, root, claudeProjectSlug(otherDir), idOther+".jsonl", claudeMainLines(idOther, otherDir, now.Add(2*time.Second), "Unrelated"), now.Add(2*time.Second))

	s := &Server{
		started: map[string]time.Time{
			"w1:p1": now,
			"w2:p1": now.Add(5 * time.Second),
		},
	}

	// Even when pane 2 polls first via a symlinked cwd, it prefers the session
	// born after its own start time (p2) rather than stealing pane 1's (p1).
	if got := s.guessClaude(root, "w2:p1", linkDir); got != p2 {
		t.Fatalf("pane 2 got %q, want %q", got, p2)
	}
	if got := s.guessClaude(root, "w1:p1", realDir); got != p1 {
		t.Fatalf("pane 1 got %q, want %q", got, p1)
	}
	// Repeated lookups stay pinned to the claimed file.
	if got := s.guessClaude(root, "w1:p1", realDir); got != p1 {
		t.Fatalf("pane 1 repeat got %q, want %q", got, p1)
	}
	// A third pane in the same directory cannot steal already-claimed sessions.
	s.startMu.Lock()
	s.started["w3:p1"] = now
	s.startMu.Unlock()
	if got := s.guessClaude(root, "w3:p1", realDir); got != "" {
		t.Fatalf("pane 3 stole claimed session %q", got)
	}
}

func TestGuessClaudeWorkerIdentityAndSubagentExclusion(t *testing.T) {
	resetClaimedForTest(t)
	root := t.TempDir()
	cwd := filepath.Join(root, "repo")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	slug := claudeProjectSlug(cwd)
	now := time.Now().UTC()

	// Unrelated/subagent files that must always be excluded.
	writeClaudeSession(t, root, slug, "agent-abc123.jsonl", []map[string]any{{
		"type":        "user",
		"cwd":         cwd,
		"isSidechain": false,
		"timestamp":   now.Add(1 * time.Second).Format(time.RFC3339Nano),
		"message":     map[string]any{"role": "user", "content": "subagent file by name"},
	}}, now.Add(1*time.Second))
	writeClaudeSession(t, root, slug, ".hidden-tmp.jsonl", claudeMainLines("hidden", cwd, now.Add(1*time.Second), "tmp"), now.Add(1*time.Second))
	writeClaudeSession(t, root, slug, "sidechain-0001.jsonl", []map[string]any{{
		"type":        "user",
		"cwd":         cwd,
		"isSidechain": true,
		"agentId":     "sub-1",
		"timestamp":   now.Add(1 * time.Second).Format(time.RFC3339Nano),
		"message":     map[string]any{"role": "user", "content": "sidechain task"},
	}}, now.Add(1*time.Second))
	// Nested subagents/ subdirectory file (Claude Code modern layout).
	nestedDir := filepath.Join(root, "projects", slug, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", "subagents")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nestedDir, "agent-nested.jsonl"), []byte(`{"type":"user","cwd":"`+cwd+`","isSidechain":true}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Empty 0-byte file must not be claimed prematurely.
	if err := os.WriteFile(filepath.Join(root, "projects", slug, "empty-0000.jsonl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	// Concurrent Calico workers + router in the same directory.
	workerBPrompt := `<pasted_content id="1">Fix parser.\n\nLocal collaboration notes for worker "worker-b" (thread chat:main):</pasted_content id="1">`
	workerAPrompt := `Fix tests.\n\nLocal collaboration notes for worker "worker-a" (thread chat:main):`
	routerPrompt := "[calico] Session start. Monitor all workers."

	workerBLog := writeClaudeSession(t, root, slug, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb.jsonl", claudeMainLines("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb", cwd, now.Add(2*time.Second), workerBPrompt), now.Add(2*time.Second))
	routerLog := writeClaudeSession(t, root, slug, "cccccccc-cccc-cccc-cccc-cccccccccccc.jsonl", claudeMainLines("cccccccc-cccc-cccc-cccc-cccccccccccc", cwd, now.Add(2*time.Second), routerPrompt), now.Add(2*time.Second))

	s := &Server{
		herdr: &Herdr{
			named: map[string]string{
				"w1:p1": "worker-a",
				"w2:p1": "worker-b",
				"w3:p1": routerName,
			},
		},
		started: map[string]time.Time{
			"w1:p1": now,
			"w2:p1": now,
			"w3:p1": now,
		},
	}

	// Before worker-a writes its own transcript, it must not steal worker-b, router, or subagent files.
	if got := s.guessClaude(root, "w1:p1", cwd); got != "" {
		t.Fatalf("worker-a before own transcript got %q, want empty", got)
	}
	if got := s.guessClaude(root, "w2:p1", cwd); got != workerBLog {
		t.Fatalf("worker-b got %q, want %q", got, workerBLog)
	}
	if got := s.guessClaude(root, "w3:p1", cwd); got != routerLog {
		t.Fatalf("router got %q, want %q", got, routerLog)
	}

	// Once worker-a's transcript lands, it matches cleanly.
	workerALog := writeClaudeSession(t, root, slug, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa.jsonl", claudeMainLines("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", cwd, now.Add(3*time.Second), workerAPrompt), now.Add(3*time.Second))
	if got := s.guessClaude(root, "w1:p1", cwd); got != workerALog {
		t.Fatalf("worker-a after creation got %q, want %q", got, workerALog)
	}
}

func TestGuessClaudeTimeWindowSlugCollisionAndConfigDir(t *testing.T) {
	resetClaimedForTest(t)
	tmp := t.TempDir()
	customCfg := filepath.Join(tmp, "custom-claude")
	homeDir := filepath.Join(tmp, "home")
	cwdA := filepath.Join(tmp, "proj_one")
	cwdB := filepath.Join(tmp, "proj-one") // collides with cwdA under Claude's slug encoding
	for _, d := range []string{customCfg, homeDir, cwdA, cwdB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	slug := claudeProjectSlug(cwdA)
	if slug != claudeProjectSlug(cwdB) {
		t.Fatalf("expected slug collision between %q and %q", cwdA, cwdB)
	}

	// Slug collision: session belongs to cwdB, must not match cwdA.
	writeClaudeSession(t, customCfg, slug, "99999999-9999-9999-9999-999999999999.jsonl", claudeMainLines("99999999-9999-9999-9999-999999999999", cwdB, now.Add(1*time.Second), "cwdB work"), now.Add(1*time.Second))
	// Older active sessions (even 4s before pane start and still written now)
	// must NEVER be matched by a brand-new pane.
	writeClaudeSession(t, customCfg, slug, "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa.jsonl", claudeMainLines("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", cwdA, now.Add(-3*time.Minute), "old active"), now)
	writeClaudeSession(t, customCfg, slug, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb.jsonl", claudeMainLines("bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb", cwdA, now.Add(-4*time.Second), "pre-start"), now)

	t.Setenv("CLAUDE_CONFIG_DIR", customCfg)
	s := &Server{
		home: homeDir,
		started: map[string]time.Time{
			"w1:p1": now,
		},
	}
	if gotPath, _ := s.findTranscript("claude", "", "", "w1:p1", cwdA); gotPath != "" {
		t.Fatalf("findTranscript before fresh session landed = %q, want empty (must reject pre-start sessions)", gotPath)
	}
	fresh := writeClaudeSession(t, customCfg, slug, "b1b1b1b1-bbbb-bbbb-bbbb-bbbbbbbbbbbb.jsonl", claudeMainLines("b1b1b1b1-bbbb-bbbb-bbbb-bbbbbbbbbbbb", cwdA, now.Add(1*time.Second), "fresh session"), now.Add(1*time.Second))
	gotPath, gotFmt := s.findTranscript("claude", "", "", "w1:p1", cwdA)
	if gotPath != fresh || gotFmt != "claude" {
		t.Fatalf("findTranscript(custom CLAUDE_CONFIG_DIR) = (%q, %q), want (%q, \"claude\")", gotPath, gotFmt, fresh)
	}

	// Reusing w1:p1 via markStarted retires the old claim so neither w1:p1 nor another pane steals it.
	s.markStarted("w1:p1")
	if got := s.guessClaude(customCfg, "w1:p1", cwdA); got != "" {
		t.Fatalf("reused pane got stale session %q, want empty", got)
	}
	s.startMu.Lock()
	s.started["w9:p1"] = now
	s.startMu.Unlock()
	if got := s.guessClaude(customCfg, "w9:p1", cwdA); got != "" {
		t.Fatalf("another pane stole retired session %q", got)
	}

	// Unknown start time: ignores >6h old files and picks the most recently written JSONL.
	cwdUnknown := filepath.Join(tmp, "proj-unknown")
	if err := os.MkdirAll(cwdUnknown, 0o755); err != nil {
		t.Fatal(err)
	}
	uSlug := claudeProjectSlug(cwdUnknown)
	writeClaudeSession(t, customCfg, uSlug, "cccccccc-cccc-cccc-cccc-cccccccccccc.jsonl", claudeMainLines("cccccccc-cccc-cccc-cccc-cccccccccccc", cwdUnknown, now.Add(-8*time.Hour), "too old"), now.Add(-8*time.Hour))
	recent := writeClaudeSession(t, customCfg, uSlug, "dddddddd-dddd-dddd-dddd-dddddddddddd.jsonl", claudeMainLines("dddddddd-dddd-dddd-dddd-dddddddddddd", cwdUnknown, now.Add(-2*time.Hour), "most recent write"), now.Add(-1*time.Minute))
	writeClaudeSession(t, customCfg, uSlug, "eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee.jsonl", claudeMainLines("eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee", cwdUnknown, now.Add(-1*time.Hour), "older write"), now.Add(-30*time.Minute))
	if got := s.guessClaude(customCfg, "w4:p1", cwdUnknown); got != recent {
		t.Fatalf("unknown start time got %q, want most recently modified %q", got, recent)
	}

	// Empty pane id or explicit missing session id never guesses.
	if p, _ := s.findTranscript("claude", "", "", "", cwdUnknown); p != "" {
		t.Fatalf("empty pane guessed %q", p)
	}
	if p, _ := s.findTranscript("claude", "id", "00000000-0000-0000-0000-000000000000", "w6:p1", cwdUnknown); p != "" {
		t.Fatalf("explicit missing session id guessed %q", p)
	}

	// When CLAUDE_CONFIG_DIR is unset, falls back to HOME/.claude (respecting HOME when s.home is empty).
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("HOME", homeDir)
	homeClaudeRoot := filepath.Join(homeDir, ".claude")
	homeCwd := filepath.Join(tmp, "home-proj")
	if err := os.MkdirAll(homeCwd, 0o755); err != nil {
		t.Fatal(err)
	}
	homeSess := writeClaudeSession(t, homeClaudeRoot, claudeProjectSlug(homeCwd), "ffffffff-ffff-ffff-ffff-ffffffffffff.jsonl", claudeMainLines("ffffffff-ffff-ffff-ffff-ffffffffffff", homeCwd, now, "from HOME"), now)
	sFromHome := &Server{started: map[string]time.Time{"w7:p1": now.Add(-1 * time.Second)}}
	if p, fmtName := sFromHome.findTranscript("claude", "", "", "w7:p1", homeCwd); p != homeSess || fmtName != "claude" {
		t.Fatalf("HOME fallback findTranscript = (%q, %q), want (%q, \"claude\")", p, fmtName, homeSess)
	}

	// Fallback scan when project directory slug uses an unexpected name, matched strictly via internal cwd.
	altCwd := filepath.Join(tmp, "alt-encoded")
	if err := os.MkdirAll(altCwd, 0o755); err != nil {
		t.Fatal(err)
	}
	altSess := writeClaudeSession(t, homeClaudeRoot, "custom-legacy-slug", "12121212-1212-1212-1212-121212121212.jsonl", claudeMainLines("12121212-1212-1212-1212-121212121212", altCwd, now, "fallback scan"), now)
	sAlt := &Server{started: map[string]time.Time{"w8:p1": now.Add(-1 * time.Second)}}
	if p, fmtName := sAlt.findTranscript("claude", "", "", "w8:p1", altCwd); p != altSess || fmtName != "claude" {
		t.Fatalf("fallback scan findTranscript = (%q, %q), want (%q, \"claude\")", p, fmtName, altSess)
	}
}

func TestZeroHookClaudeSessionBackfill(t *testing.T) {
	resetClaimedForTest(t)
	resetTitlesForTest(t)

	claudeCfg := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claudeCfg)
	cwd := filepath.Join(claudeCfg, "worker-repo")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	sid := "019a2b3c-4d5e-7f80-9a1b-2c3d4e5f6a7b"
	writeClaudeSession(t, claudeCfg, claudeProjectSlug(cwd), sid+".jsonl", claudeMainLines(sid, cwd, now, `Local collaboration notes for worker "worker-alpha" (thread chat:main):`), now)

	// Fake local herdr reporting a Claude agent with agent_session = null (SessionStart hook missing).
	h := &Herdr{
		local: &Machine{
			ID: "", Name: "test", Local: true, Online: true,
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
						var resp map[string]any
						switch req.Method {
						case "agent.list":
							resp = map[string]any{
								"id": req.ID,
								"result": map[string]any{
									"agents": []map[string]any{{
										"name":              "worker-alpha",
										"pane_id":           "w1:p1",
										"agent":             "claude",
										"agent_status":      "working",
										"interactive_ready": true,
										"cwd":               cwd,
										"agent_session":     nil,
									}},
								},
							}
						case "pane.list":
							resp = map[string]any{
								"id":     req.ID,
								"result": map[string]any{"panes": []map[string]any{{"pane_id": "w1:p1"}}},
							}
						}
						b, _ := json.Marshal(resp)
						c2.Write(append(b, '\n'))
					}
				}()
				return c1, nil
			}},
		},
		remote: map[string]*Machine{},
		names:  map[string]string{"worker-alpha": "w1:p1"},
		named:  map[string]string{"w1:p1": "worker-alpha"},
		runs:   map[string][2]string{},
		asks:   map[string]askCheck{},
	}

	s := &Server{
		herdr:   h,
		home:    claudeCfg,
		started: map[string]time.Time{"w1:p1": now.Add(-1 * time.Second)},
	}
	sp := &Super{
		s:    s,
		dir:  claudeCfg,
		st:   &State{Workers: map[string]*Worker{}, Threads: map[string]*Thread{}},
		subs: map[chan struct{}]bool{},
	}

	// 1) titles.go localSessions backfills Claude session without SessionStart hook.
	ls := s.localSessions(context.Background())
	if got := ls["w1:p1"].Session; got != sid {
		t.Fatalf("localSessions Session = %q, want %q", got, sid)
	}

	// 2) super.go liveAgents backfills Claude session without hook.
	live, ok := sp.liveAgents(context.Background())
	if !ok || live["worker-alpha"].Session != sid {
		t.Fatalf("liveAgents = %+v (ok=%v), want session %q", live, ok, sid)
	}
}
