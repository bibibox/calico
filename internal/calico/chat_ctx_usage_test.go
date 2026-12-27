package calico

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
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

func appendLog(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

func TestTranscriptContextUsage(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// Codex: the last request's tokens (not the cumulative total) and the
	// window the log names; a token_count alone shows no message.
	cx := filepath.Join(dir, "cx.jsonl")
	appendLog(t, cx, `{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}}
{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":900000},"last_token_usage":{"total_tokens":42000},"model_context_window":258400}}}
`)
	tr := newTranscript(cx, "codex")
	tr.update()
	if tr.usage.Used != 42000 || tr.usage.Window != 258400 {
		t.Fatalf("codex usage = %+v, want last 42000 / 258400", tr.usage)
	}
	appendLog(t, cx, `{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":960000},"last_token_usage":{"total_tokens":61000},"model_context_window":258400}}}
`)
	if tr.update() {
		t.Fatal("a token_count line must not count as a conversation change")
	}
	if tr.usage.Used != 61000 {
		t.Fatalf("codex usage after token_count = %+v, want 61000", tr.usage)
	}
	// A compaction drops the old figure until the next report.
	appendLog(t, cx, `{"timestamp":"2026-12-17T10:05:00Z","type":"compacted","payload":{"message":"summary"}}
`)
	tr.update()
	at := parseTimestampMs("2026-12-17T10:05:00Z")
	if tr.usage != (ctxUsage{}) || tr.compactedAt != at {
		t.Fatalf("after compaction usage=%+v compactedAt=%d, want zero / %d", tr.usage, tr.compactedAt, at)
	}
	appendLog(t, cx, `{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"total_tokens":9000},"model_context_window":258400}}}
`)
	tr.update()
	if tr.usage.Used != 9000 || tr.compactedAt != at {
		t.Fatalf("post-compaction usage=%+v compactedAt=%d", tr.usage, tr.compactedAt)
	}
	// A rewritten log starts over from nothing.
	if err := os.WriteFile(cx, []byte(`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"x"}]}}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	tr.update()
	if tr.usage != (ctxUsage{}) || tr.compactedAt != 0 {
		t.Fatalf("rewritten log kept usage=%+v compactedAt=%d", tr.usage, tr.compactedAt)
	}

	// Claude: no window in the log (never a 200K guess, even past 200K);
	// sidechains don't count; the compact summary clears the old figure.
	cl := filepath.Join(dir, "cl.jsonl")
	appendLog(t, cl, `{"type":"assistant","message":{"id":"m1","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":10,"cache_read_input_tokens":250000,"cache_creation_input_tokens":0,"output_tokens":5}}}
{"type":"assistant","isSidechain":true,"message":{"id":"m2","content":[{"type":"text","text":"sub"}],"usage":{"input_tokens":99999}}}
`)
	tc := newTranscript(cl, "claude")
	tc.update()
	if tc.usage.Used != 250015 || tc.usage.Window != 0 {
		t.Fatalf("claude usage = %+v, want 250015 with no window", tc.usage)
	}
	appendLog(t, cl, `{"type":"user","isCompactSummary":true,"timestamp":"2026-12-17T11:00:00Z","message":{"content":"This session is being continued from a previous conversation."}}
`)
	tc.update()
	if tc.usage.Used != 0 || tc.compactedAt != parseTimestampMs("2026-12-17T11:00:00Z") {
		t.Fatalf("claude after compaction usage=%+v compactedAt=%d", tc.usage, tc.compactedAt)
	}
}

// The chat stream reports usage changes as their own event, without a patch.
func TestStreamChatSendsUsageEvent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	paneID := "w1:p1"
	logPath := filepath.Join(dir, "s.jsonl")
	appendLog(t, logPath, `{"type":"user","text":"hi"}
{"type":"usage","used":50000,"window":200000}
`)
	mock := &streamChatMockHerdr{kind: "cursor", status: "idle", cwd: dir}
	srv := &Server{home: dir, herdr: &Herdr{
		local:      &Machine{Name: "hub", Home: dir, Local: true, Online: true, Agents: []string{"cursor"}, conn: mock.conn()},
		remote:     map[string]*Machine{},
		names:      map[string]string{},
		named:      map[string]string{},
		runs:       map[string][2]string{},
		asks:       map[string]askCheck{},
		lastListOK: map[string]bool{"": true},
	}}
	td := srv.bridgeTranscriptDir("cursor")
	if err := os.MkdirAll(td, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeACPPaneMeta(td, acpPaneMeta{PaneID: paneID, SessionID: "s", Path: logPath}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/api/panes/"+paneID+"/chat", nil).WithContext(ctx)
	req.SetPathValue("id", paneID)
	rec := newSSETestRecorder()
	done := make(chan struct{})
	go func() { defer close(done); srv.streamChat(rec, req) }()
	defer func() { cancel(); <-done }()

	// waitUsage returns how many patches came before the usage event with used.
	waitUsage := func(used float64) int {
		t.Helper()
		deadline := time.After(4 * time.Second)
		for {
			patches := 0
			for _, e := range rec.events() {
				switch {
				case e.Event == "patch":
					patches++
				case e.Event == "usage" && e.Data["used"] == used:
					if e.Data["window"] != float64(200000) {
						t.Fatalf("usage event = %v, want window 200000", e.Data)
					}
					return patches
				}
			}
			select {
			case <-rec.flushed:
			case <-deadline:
				t.Fatalf("no usage event with used=%v; got %+v", used, rec.events())
			}
		}
	}
	before := waitUsage(50000)
	appendLog(t, logPath, `{"type":"usage","used":64000}
`)
	if after := waitUsage(64000); after != before {
		t.Fatalf("a usage-only line sent %d extra patches", after-before)
	}
}

const statusLineSess = "0b7c2f4e-8a1d-4c3b-9e5f-6a7b8c9d0e1f"

// statusLineJSON is what Claude Code 2.1 hands its status line command.
func statusLineJSON(sess string, used int, pct string) string {
	return fmt.Sprintf(`{"session_id":%q,"transcript_path":"/p/%s.jsonl","context_window":{"total_input_tokens":%d,"total_output_tokens":7654,"context_window_size":1000000,"used_percentage":%s,"remaining_percentage":60,"current_usage":{"input_tokens":1234,"cache_read_input_tokens":148766,"cache_creation_input_tokens":10000,"output_tokens":7654}}}`, sess, sess, used, pct)
}

// The status line keeps only Claude's context report, per session. The stream
// takes it while it matches the log's latest input, following it once per slow
// poll (a later or changed report too), keeps the previous one a moment while
// Claude's report of a new turn is on its way, and otherwise goes by the log:
// after the wait, for a report from before a compaction or this run, or with
// no share or no report at all.
func TestClaudeStatusLineReport(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	snapPath := filepath.Join(dir, statusLineSess+".json")
	base := time.Now()
	setMod := func(at time.Duration) {
		t.Helper()
		if err := os.Chtimes(snapPath, base.Add(at), base.Add(at)); err != nil { // distinct, whatever the filesystem's resolution
			t.Fatal(err)
		}
	}
	write := func(stdin string, at time.Duration) {
		t.Helper()
		runStatusLine([]string{dir}, strings.NewReader(stdin))
		setMod(at)
	}

	// An empty session, a bad session id or a relative dir: nothing kept.
	runStatusLine([]string{dir}, strings.NewReader(`{"session_id":"`+statusLineSess+`","context_window":{"total_input_tokens":0,"total_output_tokens":0,"context_window_size":1000000,"used_percentage":null,"remaining_percentage":null,"current_usage":null}}`))
	runStatusLine([]string{dir}, strings.NewReader(statusLineJSON("../"+statusLineSess[3:], 160000, "40")))
	runStatusLine([]string{"rel"}, strings.NewReader(statusLineJSON(statusLineSess, 160000, "40")))
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Fatalf("kept %v", ents)
	}
	write(statusLineJSON(statusLineSess, 160000, "40"), 0)
	if b, _ := os.ReadFile(snapPath); string(b) != `{"used":160000,"pct":40,"capacity":1000000}` {
		t.Fatalf("kept %s", b)
	}

	sl := &statusLineCtx{path: snapPath, since: base.Add(-time.Minute)}
	native := func(used int, pct float64, compactedAt int64) ctxReport {
		return ctxReport{Used: used, CompactedAt: compactedAt, Native: true, Pct: pct, Capacity: 1000000}
	}
	iv, now := streamChatSlowInterval, base
	// Claude's report of the log's latest turn: its share and input, the model's capacity, no window.
	got, hold := sl.report(ctxReport{Used: 167654}, 160000, ctxReport{}, now)
	if hold || got != native(160000, 40, 0) {
		t.Fatalf("matched = %+v hold=%v", got, hold)
	}
	last := got
	// The log moves on first: the previous report stands until Claude's comes,
	// seen at the next look, not before.
	if got, hold = sl.report(ctxReport{Used: 177654}, 170000, last, now); !hold {
		t.Fatalf("no wait for Claude's report: %+v", got)
	}
	write(statusLineJSON(statusLineSess, 170000, "17"), time.Second)
	if _, hold = sl.report(ctxReport{Used: 177654}, 170000, last, now.Add(iv/2)); !hold {
		t.Fatal("looked again within the interval")
	}
	now = now.Add(iv)
	if got, hold = sl.report(ctxReport{Used: 177654}, 170000, last, now); hold || got != native(170000, 17, 0) {
		t.Fatalf("after Claude's report = %+v hold=%v", got, hold)
	}
	last = got
	// Long past the wait, the same input gets a new share: it follows.
	write(statusLineJSON(statusLineSess, 170000, "16"), 5*time.Second)
	now = base.Add(6 * time.Second)
	if got, _ = sl.report(ctxReport{Used: 177654}, 170000, last, now); got != native(170000, 16, 0) {
		t.Fatalf("same input, new share = %+v", got)
	}
	last = got
	// A report later than the wait: the log's figure meanwhile, then Claude's.
	c := ctxReport{Used: 187654}
	if _, hold = sl.report(c, 180000, last, now); !hold {
		t.Fatal("no wait for a new turn")
	}
	now = now.Add(statusLineWait)
	if got, hold = sl.report(c, 180000, last, now); hold || got != c {
		t.Fatalf("after the wait = %+v hold=%v, want the log's %+v", got, hold, c)
	}
	write(statusLineJSON(statusLineSess, 180000, "18"), 10*time.Second)
	now = now.Add(iv)
	if got, _ = sl.report(c, 180000, c, now); got != native(180000, 18, 0) {
		t.Fatalf("late report = %+v", got)
	}
	last = got
	// A compaction shows at once, even with the next turn in the same read; a
	// report from before it never counts after, not even for the same input.
	cAt := base.Add(15 * time.Second).UnixMilli()
	c = ctxReport{CompactedAt: cAt}
	if got, hold = sl.report(c, 0, last, now); hold || got != c {
		t.Fatalf("compaction = %+v hold=%v", got, hold)
	}
	write(statusLineJSON(statusLineSess, 9000, "1"), 12*time.Second)
	c = ctxReport{Used: 9500, CompactedAt: cAt}
	if got, hold = sl.report(c, 9000, last, now); hold || got != c {
		t.Fatalf("a pre-compaction report was used: %+v hold=%v", got, hold)
	}
	// 0 is a share Claude reported, not a missing one.
	write(statusLineJSON(statusLineSess, 9000, "0"), 20*time.Second)
	now = now.Add(iv)
	if got, _ = sl.report(c, 9000, last, now); got != native(9000, 0, cAt) {
		t.Fatalf("0%% report = %+v", got)
	}
	// A report from before this pane's run (the last run of a resumed session) doesn't count.
	stale := &statusLineCtx{path: snapPath, since: base.Add(time.Hour)}
	if got, _ = stale.report(c, 9000, ctxReport{}, now); got != c {
		t.Fatalf("an earlier run's report was used: %+v", got)
	}
	// No report any more, or one without a share: the log's figure.
	if err := os.Remove(snapPath); err != nil {
		t.Fatal(err)
	}
	now = now.Add(iv)
	if got, _ = sl.report(c, 9000, ctxReport{}, now); got != c {
		t.Fatalf("a removed report = %+v", got)
	}
	if err := os.WriteFile(snapPath, []byte(`{"used":9000,"capacity":1000000}`), 0o600); err != nil {
		t.Fatal(err)
	}
	setMod(25 * time.Second)
	now = now.Add(iv)
	if got, _ = sl.report(c, 9000, ctxReport{}, now); got != c {
		t.Fatalf("a report without pct = %+v", got)
	}
}

// A self-built Claude pane's chat carries Claude's own report of the turn the log has.
func TestStreamChatClaudeStatusLine(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	paneID := "w1:p1"
	logPath := filepath.Join(dir, statusLineSess+".jsonl")
	appendLog(t, logPath, `{"type":"assistant","message":{"id":"m1","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":1234,"cache_read_input_tokens":148766,"cache_creation_input_tokens":10000,"output_tokens":7654}}}
`)
	mock := &streamChatMockHerdr{kind: "claude", status: "idle", cwd: dir, session: map[string]any{"kind": "path", "value": logPath}}
	srv := &Server{home: dir, dataDir: dir, herdr: &Herdr{
		local:      &Machine{Name: "hub", Home: dir, Local: true, Online: true, Agents: []string{"claude"}, conn: mock.conn()},
		remote:     map[string]*Machine{},
		names:      map[string]string{},
		named:      map[string]string{},
		runs:       map[string][2]string{},
		asks:       map[string]askCheck{},
		lastListOK: map[string]bool{"": true},
		born:       map[string]time.Time{paneID: time.Now().Add(-time.Minute)},
	}}
	runStatusLine([]string{srv.statusLineDir()}, strings.NewReader(statusLineJSON(statusLineSess, 160000, "40")))
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/api/panes/"+paneID+"/chat", nil).WithContext(ctx)
	req.SetPathValue("id", paneID)
	rec := newSSETestRecorder()
	done := make(chan struct{})
	go func() { defer close(done); srv.streamChat(rec, req) }()
	defer func() { cancel(); <-done }()

	deadline := time.After(4 * time.Second)
	for {
		for _, e := range rec.events() {
			if e.Event == "usage" {
				if e.Data["native"] != true || e.Data["used"] != float64(160000) || e.Data["pct"] != float64(40) ||
					e.Data["capacity"] != float64(1000000) || e.Data["window"] != nil {
					t.Fatalf("usage = %v, want Claude's 40%% with 160000 input and 1M capacity, no window", e.Data)
				}
				return
			}
		}
		select {
		case <-rec.flushed:
		case <-deadline:
			t.Fatalf("no usage event; got %+v", rec.events())
		}
	}
}

// The web's self-built Claude sessions, new or continued, get Calico's status
// line for their own process. Other launches, a launch with settings of its
// own, and a user's own status line are left alone; Orca's draws nothing here.
func TestClaudeStatusLineLaunch(t *testing.T) {
	home := t.TempDir()
	dataDir := filepath.Join(home, ".calico")
	cfgDir := filepath.Join(home, ".claude")
	t.Setenv("CALICO_HOME", dataDir) // where calicoBinFor keeps a test binary
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	prev, had := binCache.Load("claude")
	binCache.Store("claude", writeExecutable(t, home, "claude", "#!/bin/sh\nexit 0\n"))
	t.Cleanup(func() {
		if had {
			binCache.Store("claude", prev)
		} else {
			binCache.Delete("claude")
		}
	})
	history.Lock()
	orig, origLoaded := history.list, history.loaded
	history.list, history.loaded = []*Ended{{Kind: "claude", Session: statusLineSess, CalicoBorn: true}}, true
	history.Unlock()
	t.Cleanup(func() {
		history.Lock()
		history.list, history.loaded = orig, origLoaded
		history.Unlock()
	})

	var mu sync.Mutex
	var started [][]string
	var typed []string // wrapper command lines
	sock := filepath.Join(home, "herdr.sock")
	startFakeHerdrSocket(t, sock, func(method string, p map[string]any) (any, *HerdrError, bool) {
		switch method {
		case "workspace.create":
			return map[string]any{"workspace": map[string]any{"workspace_id": "w1"}, "root_pane": map[string]any{"pane_id": "w1:p1"}}, nil, false
		case "pane.send_input":
			mu.Lock()
			typed = append(typed, p["text"].(string))
			mu.Unlock()
		case "agent.get":
			return map[string]any{"agent": map[string]any{"agent": "claude", "agent_status": "idle"}}, nil, false
		case "agent.start":
			var args []string
			raw, _ := p["args"].([]any)
			for _, a := range raw {
				args = append(args, a.(string))
			}
			mu.Lock()
			started = append(started, args)
			mu.Unlock()
		}
		return map[string]any{}, nil, false
	})
	s := &Server{herdr: newHerdr(sock, "local", home), home: home, dataDir: dataDir}
	launch := func(body string) []string {
		t.Helper()
		mu.Lock()
		n := len(started)
		mu.Unlock()
		rec := httptest.NewRecorder()
		s.launchAgent(rec, httptest.NewRequest(http.MethodPost, "/api/agents", strings.NewReader(body)))
		mu.Lock()
		defer mu.Unlock()
		if rec.Code != http.StatusOK || len(started) != n+1 {
			t.Fatalf("launch %s = %d %s", body, rec.Code, rec.Body)
		}
		return started[n]
	}
	// statusLine is the status line command a launch's --settings give Claude ("" for none: no statusLine key);
	// every launch's settings hold the SessionStart hook that keeps HERDR_ENV out of its tools, and nothing else.
	statusLine := func(args []string) string {
		t.Helper()
		i := slices.Index(args, "--settings")
		var keys map[string]json.RawMessage
		var v struct {
			StatusLine struct{ Type, Command string }
			Hooks      struct {
				SessionStart []struct {
					Hooks []struct{ Type, Command string }
				}
			}
		}
		want := []string{"hooks"}
		if i >= 0 && json.Unmarshal([]byte(args[i+1]), &keys) == nil && keys["statusLine"] != nil {
			want = append(want, "statusLine")
		}
		if i < 0 || json.Unmarshal([]byte(args[i+1]), &v) != nil || slices.Contains(args[i+1:], "--settings") ||
			!slices.Equal(slices.Sorted(maps.Keys(keys)), want) || len(want) == 2 && (v.StatusLine.Type != "command" || v.StatusLine.Command == "") ||
			len(v.Hooks.SessionStart) != 1 || len(v.Hooks.SessionStart[0].Hooks) != 1 ||
			v.Hooks.SessionStart[0].Hooks[0].Type != "command" || !strings.Contains(v.Hooks.SessionStart[0].Hooks[0].Command, `echo 'unset HERDR_ENV' >> "$CLAUDE_ENV_FILE"`) {
			t.Fatalf("settings in %q", args)
		}
		return v.StatusLine.Command
	}
	ours := " _statusline " + shellQuote(filepath.Join(dataDir, "claude-context"))
	fresh := `{"kind":"claude","name":"mine","cwd":"` + home + `"}`
	resume := func(sess string) string {
		return `{"kind":"claude","name":"mine","cwd":"` + home + `","args":["--resume","` + sess + `"]}`
	}

	if args := launch(fresh); !strings.HasSuffix(statusLine(args), ours) || !slices.Contains(args, "--session-id") {
		t.Fatalf("new session args = %q", args)
	}
	if args := launch(resume(statusLineSess)); !strings.HasSuffix(statusLine(args), ours) || !slices.Equal(args[:2], []string{"--resume", statusLineSess}) {
		t.Fatalf("continued session args = %q", args)
	}
	if args := launch(resume("1b7c2f4e-8a1d-4c3b-9e5f-6a7b8c9d0e1f")); statusLine(args) != "" {
		t.Fatalf("a conversation Calico didn't start got the status line: %q", args)
	}
	// The router's launches get it too: its window is Claude's report.
	router := &Super{s: s, dir: home}
	routerLaunch := func() []string {
		t.Helper()
		mu.Lock()
		n := len(started)
		mu.Unlock()
		if _, _, err := router.startRouterAgent(context.Background(), routerName, "claude", routerLaunchPlan{}, statusLineSess); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(started) != n+1 {
			t.Fatal("router not started")
		}
		return started[n]
	}
	if args := routerLaunch(); !strings.HasSuffix(statusLine(args), ours) {
		t.Fatalf("router args = %q", args)
	}
	// The end-of-turn tools (claude_tools.go) are a personal session's of Calico's own, new or continued: never the router's.
	tools := func(args []string) bool {
		return slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "--mcp-config=") })
	}
	if a, b, c, d := tools(launch(fresh)), tools(launch(resume(statusLineSess))), tools(launch(resume("1b7c2f4e-8a1d-4c3b-9e5f-6a7b8c9d0e1f"))), tools(routerLaunch()); !a || !b || c || d {
		t.Fatalf("tools: new %t, continued %t, another's %t, the router's %t", a, b, c, d)
	}
	// Through a wrapper too, after its own args, unless those bring settings.
	wrapper := writeExecutable(t, home, "launcher", "#!/bin/sh\nexit 0\n")
	router.st, s.sup = defaultState(home), router
	wrapped := func(own ...string) string {
		t.Helper()
		router.st.Settings.EngineOverrides = map[string]EngineLaunchOverride{"claude": {Command: wrapper, Args: own}}
		mu.Lock()
		n := len(typed)
		mu.Unlock()
		if _, _, err := router.startRouterAgent(context.Background(), routerName, "claude", routerLaunchPlan{}, statusLineSess); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(typed) != n+1 {
			t.Fatal("wrapper not started")
		}
		return typed[n]
	}
	quoted := func(ws ...string) string {
		for i, w := range ws {
			ws[i] = shellQuote(w)
		}
		return strings.Join(ws, " ")
	}
	if line := wrapped("--verbose"); !strings.Contains(line, quoted(wrapper, "--verbose", "--resume", statusLineSess, "--settings")+" ") || !strings.Contains(line, "_statusline") {
		t.Fatalf("wrapper command = %q", line)
	}
	if line, want := wrapped("--settings", "team.json"), quoted(wrapper, "--settings", "team.json", "--resume", statusLineSess); !strings.HasSuffix(line, want) {
		t.Fatalf("wrapper command = %q, want it to end %q", line, want)
	}
	router.st.Settings.EngineOverrides, s.sup = nil, nil
	if own := []string{"--settings", "team.json"}; !slices.Equal(must(s.claudeSettingsArgs(context.Background(), own, home, true)), own) {
		t.Fatal("a launch's own settings were overridden")
	}
	writeSettings := func(cmd string) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"statusLine": map[string]string{"type": "command", "command": cmd}})
		if err := os.MkdirAll(cfgDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cfgDir, "settings.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeSettings(`if [ -n "${ORCA_PANE_KEY-}" ]; then /bin/sh "$HOME/.orca/agent-hooks/claude-statusline.sh"; fi`)
	if args := must(s.claudeSettingsArgs(context.Background(), nil, home, true)); !strings.HasSuffix(statusLine(args), ours) {
		t.Fatalf("Orca's status line kept ours out: %q", args)
	}
	writeSettings(`[ -n "$ORCA_PANE_KEY" ] && echo in-orca`)
	if args := must(s.claudeSettingsArgs(context.Background(), nil, home, true)); statusLine(args) != "" {
		t.Fatalf("a command merely naming ORCA_PANE_KEY was overridden: %q", args)
	}
	writeSettings("~/bin/my-statusline")
	if args := launch(fresh); statusLine(args) != "" {
		t.Fatalf("the user's own status line was overridden: %q", args)
	}
	if args := routerLaunch(); statusLine(args) != "" {
		t.Fatalf("the user's own status line was overridden for the router: %q", args)
	}
}
