package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// How Calico decides what an agent starts or resumes with: the settings a
// launch is planned from, what it inherits and records, and the argv and env
// each entry point hands its launcher. Full launch paths are covered by the
// integration tests; one worker resume regression here runs end to end.

func TestAgentLaunchPlans(t *testing.T) {
	t.Parallel()
	const bin = "/opt/calico/bin/calico"
	codexBypass, claudeBypass := "--dangerously-bypass-approvals-and-sandbox", "--dangerously-skip-permissions"
	allow := strings.Join(calicoAllow(bin), ",")
	def := Settings{WorkerKind: "codex", WorkerModel: "def-model", WorkerEffort: "medium"}
	ask := def
	ask.AskPermissions = true
	tui := &AgentPluginSpec{ID: "ltui", Protocol: "tui", Command: "ltui", ModelFlag: "--model", EffortFlag: "--reasoning", Efforts: []string{"low", "high"},
		ModelEnv: "LTUI_MODEL", BypassArgs: []string{"--yolo"}, BypassEnv: map[string]string{"LTUI_YOLO": "1"}}
	acp := &AgentPluginSpec{ID: "lacp", Protocol: "acp", Command: "lacp", Efforts: []string{"low", "high"}}
	noEffort := &AgentPluginSpec{ID: "p", Protocol: "acp", Command: "p"}
	reopen := []string{"--resume", "s1"}
	doubao := []string{"--model", defaultDoubaoModel, "--effort", defaultDoubaoEffort}
	engineDefs := Settings{WorkerKind: "codex", WorkerModel: "def-model", EngineDefaultEfforts: map[string]string{"claude": "max", "codex": "xhigh"}}
	for _, tc := range []struct {
		name    string
		plan    agentLaunchPlan
		session string
		native  bool      // a worker on the native launcher, through nativeArgv
		want    []string  // the argv the entry point hands its launcher
		run     [2]string // the model/effort recorded for the worker and pane
		bypass  bool      // a TUI plugin's bypass env
	}{
		{name: "spawn: the default kind fills only the empty field", plan: spawnLaunch(def, "codex", "codex", nil, nil, "", "high"), native: true,
			want: []string{"-m", "def-model", "-c", `model_reasoning_effort="high"`, codexBypass}, run: [2]string{"def-model", "high"}, bypass: true},
		{name: "spawn: nothing chosen takes both defaults; native resume goes first", plan: spawnLaunch(def, "codex", "codex", nil, nil, "", ""), session: "sess-r", native: true,
			want: []string{"resume", "sess-r", "-m", "def-model", "-c", `model_reasoning_effort="medium"`, codexBypass}, run: [2]string{"def-model", "medium"}, bypass: true},
		{name: "spawn: another kind keeps its own defaults and drops an effort it can't take", plan: spawnLaunch(def, "claude", "claude", nil, nil, "opus-x", "default"), session: "sess-c", native: true,
			want: []string{"--resume", "sess-c", "--model", "opus-x", claudeBypass, "--allowedTools", allow}, run: [2]string{"opus-x", ""}, bypass: true},
		{name: "spawn: asking permissions drops only the bypass flag; Claude may still report", plan: spawnLaunch(ask, "claude", "claude", nil, nil, "", ""), native: true,
			want: []string{"--allowedTools", allow}},
		{name: "spawn: the default kind matches through its alias", plan: spawnLaunch(Settings{WorkerKind: "antigravity", WorkerModel: "g-model"}, "agy", "agy", nil, nil, "", ""), native: true,
			want: []string{"--model", "g-model", claudeBypass}, run: [2]string{"g-model", ""}, bypass: true},
		{name: "spawn: an engine default fills an effort nobody chose", plan: spawnLaunch(engineDefs, "claude", "claude", nil, nil, "opus-x", ""), native: true,
			want: []string{"--model", "opus-x", "--effort", "max", claudeBypass, "--allowedTools", allow}, run: [2]string{"opus-x", "max"}, bypass: true},
		{name: "spawn: a chosen effort beats the engine default", plan: spawnLaunch(engineDefs, "codex", "codex", nil, nil, "", "low"), native: true,
			want: []string{"-m", "def-model", "-c", `model_reasoning_effort="low"`, codexBypass}, run: [2]string{"def-model", "low"}, bypass: true},
		{name: "spawn: a remote tui gets only resume args; its node expands the rest", plan: spawnLaunch(def, "rtui", "rtui", nil, &AgentPluginView{Protocol: "tui"}, "m1", "high"), session: "sess-t",
			want: []string{"--resume", "sess-t"}, run: [2]string{"m1", ""}, bypass: true},
		{name: "spawn: a remote acp gets resume first, then model, effort and -y", plan: spawnLaunch(def, "racp", "racp", nil, &AgentPluginView{Protocol: "acp", Efforts: []string{"high"}}, "m1", "high"), session: "sess-a",
			want: []string{"--resume", "sess-a", "--model", "m1", "--effort", "high", "-y"}, run: [2]string{"m1", "high"}, bypass: true},
		{name: "spawn: a remote acp without efforts, asking permissions", plan: spawnLaunch(ask, "racp", "racp", nil, &AgentPluginView{Protocol: "acp"}, "m1", "high"),
			want: []string{"--model", "m1"}, run: [2]string{"m1", ""}},
		{name: "spawn: a local tui puts resume first and bypasses", plan: spawnLaunch(def, "ltui", "ltui", tui, nil, "m1", "high"), session: "sess-l",
			want: []string{"--resume", "sess-l", "--model", "m1", "--reasoning", "high", "--yolo"}, run: [2]string{"m1", "high"}, bypass: true},
		{name: "spawn: a local tui asking permissions", plan: spawnLaunch(ask, "ltui", "ltui", tui, nil, "m1", "high"),
			want: []string{"--model", "m1", "--reasoning", "high"}, run: [2]string{"m1", "high"}},
		{name: "spawn: a local acp on the native launcher gets no allowedTools", plan: spawnLaunch(def, "lacp", "lacp", acp, nil, "m1", "high"), session: "sess-b", native: true,
			want: []string{"--resume", "sess-b", "--model", "m1", "--effort", "high", "-y"}, run: [2]string{"m1", "high"}, bypass: true},
		{name: "spawn: a local plugin without effort support drops it", plan: spawnLaunch(def, "p", "p", noEffort, nil, "m", "high"),
			want: []string{"--model", "m", "-y"}, run: [2]string{"m", ""}, bypass: true},
		{name: "self-heal: the last run when nothing was chosen, bypass regardless", plan: selfHealLaunch(&Worker{Kind: "codex", Run: &[2]string{"o3", "high"}}, "codex"), session: "sess-h", native: true,
			want: []string{"resume", "sess-h", "-m", "o3", "-c", `model_reasoning_effort="high"`, codexBypass}, run: [2]string{"o3", "high"}},
		{name: "self-heal: no defaults for the default kind", plan: selfHealLaunch(&Worker{Kind: "codex"}, "codex"), session: "sess-h", native: true,
			want: []string{"resume", "sess-h", codexBypass}},
		{name: "self-heal: what it runs with, an engine default effort included", plan: selfHealLaunch(&Worker{Kind: "claude", Model: "opus-x", Run: &[2]string{"opus-x", "max"}}, "claude"), session: "sess-h", native: true,
			want: []string{"--resume", "sess-h", "--model", "opus-x", "--effort", "max", claudeBypass, "--allowedTools", allow}, run: [2]string{"opus-x", "max"}},
		{name: "manual: tui plugin flags, then the caller's args; no bypass", plan: manualLaunch("ltui", "ltui", tui, "m1", "high", []string{"--resume", "s9"}, nil),
			want: []string{"--model", "m1", "--reasoning", "high", "--resume", "s9"}, run: [2]string{"m1", "high"}},
		{name: "manual: an acp plugin reopening with nothing chosen keeps the session's model", plan: manualLaunch("lacp", "lacp", acp, "", "", reopen, nil), want: reopen},
		{name: "manual: an acp plugin reopening with an effort passes it first", plan: manualLaunch("lacp", "lacp", acp, "", "high", reopen, nil),
			want: []string{"--effort", "high", "--resume", "s1"}, run: [2]string{"", "high"}},
		{name: "manual: a plugin effort it can't take is dropped before deciding", plan: manualLaunch("p", "p", noEffort, "", "high", reopen, nil), want: reopen},
		{name: "manual: built-in flags, then the caller's args; no bypass", plan: manualLaunch("codex", "codex", nil, "gpt-x", "high", []string{"resume", "s5"}, nil),
			want: []string{"-m", "gpt-x", "-c", `model_reasoning_effort="high"`, "resume", "s5"}, run: [2]string{"gpt-x", "high"}},
		{name: "manual: a built-in bridge reopening with nothing chosen keeps the session's model", plan: manualLaunch("doubao", "doubao", nil, "", "", reopen, nil), want: reopen},
		{name: "manual: ...even with an engine default configured", plan: manualLaunch("doubao", "doubao", nil, "", "", reopen, map[string]string{"doubao": "low"}), want: reopen},
		{name: "manual: a built-in bridge fresh launch gets its default model", plan: manualLaunch("doubao", "doubao", nil, "", "", nil, nil), want: doubao, run: [2]string{"", defaultDoubaoEffort}},
		{name: "manual: a fresh built-in launch takes the engine default", plan: manualLaunch("claude", "claude", nil, "", "", nil, map[string]string{"claude": "high"}),
			want: []string{"--effort", "high"}, run: [2]string{"", "high"}},
		{name: "manual: a built-in bridge counts any requested effort as a choice, even one it drops", plan: manualLaunch("doubao", "doubao", nil, "", "default", reopen, nil),
			want: append(slices.Clone(doubao), reopen...), run: [2]string{"", defaultDoubaoEffort}},
	} {
		got := tc.plan.argv(tc.session)
		if tc.native {
			got = tc.plan.nativeArgv(tc.session, bin)
		}
		if !slices.Equal(got, tc.want) || [2]string{tc.plan.model, tc.plan.effort} != tc.run || tc.plan.bypass != tc.bypass {
			t.Errorf("%s:\nargv %q run %q/%q bypass %v\nwant %q %q bypass %v", tc.name, got, tc.plan.model, tc.plan.effort, tc.plan.bypass, tc.want, tc.run, tc.bypass)
		}
		if tc.plan.canon == "ltui" { // the launch's model env, plus the bypass env when bypassing
			env := tc.plan.tuiOverride(tui).Env
			if env["LTUI_MODEL"] != "m1" || (env["LTUI_YOLO"] == "1") != tc.bypass {
				t.Errorf("%s: tui env = %v", tc.name, env)
			}
		}
	}

	// Every start attempt builds its own argv, even when flags has spare room,
	// so a retried start neither shares nor stacks flags.
	p := agentLaunchPlan{canon: "claude", flags: append(make([]string, 0, 8), "--model", "m")}
	first, second := p.nativeArgv("", bin), p.nativeArgv("", bin)
	first[0] = "changed"
	if second[0] != "--model" || len(p.flags) != 2 || strings.Count(strings.Join(second, " "), "--allowedTools") != 1 {
		t.Fatalf("argv shares or stacks: first %q second %q flags %q", first, second, p.flags)
	}
}

// A resumed worker keeps a requested model/effort as is, else its recorded
// pair, else the pair it last ran with; only then do the current defaults of
// its kind fill what is still empty.
func TestResumeInheritsThenFillsDefaults(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		defaultKind   string
		old           Worker
		model, effort string // requested
		inherit, run  [2]string
	}{
		{"the last run when nothing was recorded or requested", "codex",
			Worker{Run: &[2]string{"o3", ""}}, "", "", [2]string{"o3", ""}, [2]string{"o3", "medium"}},
		{"a recorded pair wins over the last run", "claude",
			Worker{Model: "o3", Run: &[2]string{"x", "max"}}, "", "", [2]string{"o3", ""}, [2]string{"o3", ""}},
		{"any requested field blocks inheritance", "claude",
			Worker{Model: "o3", Effort: "high"}, "", "low", [2]string{"", "low"}, [2]string{"", "low"}},
		{"a requested model, then the default effort", "codex",
			Worker{Model: "o3", Effort: "high"}, "gpt-x", "", [2]string{"gpt-x", ""}, [2]string{"gpt-x", "medium"}},
		{"nothing anywhere takes both defaults", "codex",
			Worker{}, "", "", [2]string{}, [2]string{"def-model", "medium"}},
	} {
		model, effort := inheritRun(tc.model, tc.effort, &tc.old)
		p := spawnLaunch(Settings{WorkerKind: tc.defaultKind, WorkerModel: "def-model", WorkerEffort: "medium"}, "codex", "codex", nil, nil, model, effort)
		if [2]string{model, effort} != tc.inherit || [2]string{p.model, p.effort} != tc.run {
			t.Errorf("%s: inherited %q/%q, run %q/%q; want %q, run %q", tc.name, model, effort, p.model, p.effort, tc.inherit, tc.run)
		}
	}
}

// The router launches from one settings snapshot, quota fallback included:
// args, run and launch config all come from it, and a reopened session's
// native resume args go first.
func TestRouterLaunchPlanFollowsFallbackSnapshot(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	st := &sp.st.Settings
	st.RouterKind, st.RouterModel, st.RouterEffort = "codex", "gpt-primary", "xhigh"
	st.RouterArgs, st.AskPermissions = []string{"--verbose"}, false
	st.EngineOverrides = map[string]EngineLaunchOverride{"claude": {Command: "/opt/mock-engine"}}
	sp.setRouterFallbackLocked(&routerFallbackState{Active: true, FromKind: "codex", FromModel: "gpt-primary", ToKind: "claude", ToModel: "claude-fb"})

	flags := []string{"--verbose", "--model", "claude-fb", "--effort", "xhigh", "--dangerously-skip-permissions"}
	if got := sp.routerArgsLocked(); !slices.Equal(got, flags) {
		t.Fatalf("routerArgsLocked under fallback = %q, want %q", got, flags)
	}
	snap := sp.effectiveRouterSettingsLocked()
	if snap.RouterKind != "claude" || snap.RouterModel != "claude-fb" || snap.RouterEffort != "xhigh" {
		t.Fatalf("effective router settings = %s/%s/%s, want claude/claude-fb/xhigh", snap.RouterKind, snap.RouterModel, snap.RouterEffort)
	}
	p := sp.routerLaunchPlanFor(snap)
	if got, want := p.argv("claude", "sess-r1"), append([]string{"--resume", "sess-r1"}, flags...); !slices.Equal(got, want) {
		t.Fatalf("router argv = %q, want %q", got, want)
	}
	if p.run != [2]string{"claude-fb", "xhigh"} {
		t.Fatalf("router run = %q, want the fallback model with the carried effort", p.run)
	}
	want := routerLaunchConfig{Kind: "claude", Model: "claude-fb", Effort: "xhigh", Args: []string{"--verbose"}, OverrideCmd: "/opt/mock-engine"}
	if !routerLaunchEqual(p.config, want) {
		t.Fatalf("router launch config = %+v, want %+v", p.config, want)
	}
	if st.RouterKind != "codex" || st.RouterModel != "gpt-primary" {
		t.Fatalf("primary router settings changed: %s/%s", st.RouterKind, st.RouterModel)
	}
}

func TestDreamLaunchArgs(t *testing.T) {
	t.Parallel()
	claudeRouter := []string{"--verbose", "--model", "r-model", "--effort", "max", "--dangerously-skip-permissions"}
	claudeWorker := []string{"--verbose", "--model", "w-model", "--effort", "high", "--dangerously-skip-permissions"}
	codexFallback := []string{"--verbose", "-m", "gpt-fb", "-c", `model_reasoning_effort="max"`, "--dangerously-bypass-approvals-and-sandbox"}
	for _, tc := range []struct {
		name                    string
		workerKind, workerModel string
		fallback                bool
		want                    []string // before the memory allow-list a Claude router gets
	}{
		{"same kind dreams on the worker model", "claude", "w-model", false, claudeWorker},
		{"no worker model keeps the router args", "claude", "", false, claudeRouter},
		{"another worker kind keeps the router args", "codex", "w-model", false, claudeRouter},
		{"the worker-model branch stays on the primary kind under a fallback", "claude", "w-model", true, claudeWorker},
		{"otherwise the fallback applies through the router args", "claude", "", true, codexFallback},
	} {
		sp, _, _ := newPendingTestEnv(t)
		sp.bin = "calico"
		sp.mu.Lock()
		st := &sp.st.Settings
		st.RouterKind, st.RouterModel, st.RouterEffort, st.RouterArgs = "claude", "r-model", "max", []string{"--verbose"}
		st.WorkerKind, st.WorkerModel, st.WorkerEffort, st.AskPermissions = tc.workerKind, tc.workerModel, "high", false
		if tc.fallback {
			sp.setRouterFallbackLocked(&routerFallbackState{Active: true, FromKind: "claude", ToKind: "codex", ToModel: "gpt-fb"})
		}
		want := append(slices.Clone(tc.want), "--allowedTools", strings.Join(calicoAllow(sp.bin, memoryRules(sp.routerDir())...), ","))
		got := sp.dreamArgsLocked()
		sp.mu.Unlock()
		if !slices.Equal(got, want) {
			t.Errorf("%s: dreamArgsLocked = %q\nwant %q", tc.name, got, want)
		}
	}
}

// End to end through the worker resume entry (spawn --resume): the ended
// worker's last run is inherited, the default kind's effort fills what it
// left empty, and the native launcher gets the resume args first.
func TestWorkerResumeEntryInheritsLastRun(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var starts [][]string
	remote := &stwMockHerdr{onAgentStart: func(_ context.Context, m *stwMockHerdr, params map[string]any) (any, error) {
		var args []string
		raw, _ := params["args"].([]any)
		for _, v := range raw {
			args = append(args, fmt.Sprint(v))
		}
		mu.Lock()
		starts = append(starts, args)
		mu.Unlock()
		pid, _ := params["pane_id"].(string)
		name, _ := params["name"].(string)
		kind, _ := params["kind"].(string)
		m.mu.Lock()
		defer m.mu.Unlock()
		for i := range m.panes {
			if m.panes[i].paneID == pid {
				m.panes[i].name, m.panes[i].kind, m.panes[i].status, m.panes[i].ready = name, kind, "idle", true
			}
		}
		return map[string]any{"ok": true}, nil
	}}
	srv, sp, dir := newStartupTrustWatchdogEnv(t, &stwMockHerdr{}, map[string]*stwMockHerdr{"mac": remote})
	sp.mu.Lock()
	st := &sp.st.Settings
	st.WorkerKind, st.WorkerModel, st.WorkerEffort, st.AskPermissions = "codex", "def-model", "medium", false
	sp.st.Workers["wk-old"] = &Worker{Name: "wk-old", Kind: "codex", Machine: "mac", Cwd: dir, Thread: mainThread, Status: workerStatusDone,
		Ended: true, Session: "sess-old", Run: &[2]string{"o3", ""}, CreatedAt: time.Now().Add(-time.Hour)}
	sp.mu.Unlock()

	body, _ := json.Marshal(map[string]any{"resume": "wk-old", "task": "continue"})
	req := httptest.NewRequest("POST", "/api/super/spawn", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer test-tok")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Routes().ServeHTTP(rec, req)
	if rec.Code != 202 {
		t.Fatalf("spawn --resume = %d %s", rec.Code, rec.Body.String())
	}
	var w *Worker
	waitUntil(t, 10*time.Second, "the resumed worker to leave starting", func() bool {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		if cur := sp.st.Workers["wk-old"]; cur != nil && (cur.Ended || cur.Status != workerStatusStarting) {
			w = cloneWorker(cur)
		}
		return w != nil
	})
	if w.Ended || w.Model != "o3" || w.Effort != "" || w.Run == nil || *w.Run != [2]string{"o3", "medium"} {
		t.Fatalf("resumed worker = %+v; want model o3, no effort, run o3/medium", w)
	}
	if w.Machine != "mac" {
		t.Fatalf("resumed worker machine = %q, want mac", w.Machine)
	}
	// Its pane has a sid from its start on, of a session there ("sess-old" is no full Codex id: one made for it).
	var kind, machine string
	if err := sp.db.QueryRow(`SELECT s.kind, s.machine FROM session_bindings b JOIN sessions s ON s.id = b.sid WHERE b.pane = ?`, w.PaneID).
		Scan(&kind, &machine); err != nil || kind != "codex" || machine != "mac" {
		t.Fatalf("pane %s bound to a %q session on %q: %v", w.PaneID, kind, machine, err)
	}
	want := withCodexNoUpdateCheck([]string{"resume", "sess-old", "-m", "o3", "-c", `model_reasoning_effort="medium"`, "--dangerously-bypass-approvals-and-sandbox"})
	mu.Lock()
	defer mu.Unlock()
	if len(starts) != 1 || !slices.Equal(starts[0], want) {
		t.Fatalf("agent.start args = %q, want one start with %q", starts, want)
	}
	if run, ok := srv.herdr.Run(w.PaneID); !ok || *run != [2]string{"o3", "medium"} {
		t.Fatalf("pane run = %v, want o3/medium", run)
	}
}

// A local Codex / Claude Code launch the page asks early for answers with its
// pane before the agent is ready, then on a second line with the plain reply.
// The launch goes on, first task included, when the page leaves after the pane.
func TestEarlyLaunchAnswersWithPaneFirst(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CALICO_HOME", filepath.Join(home, ".calico"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	prev, had := binCache.Load("claude")
	binCache.Store("claude", writeExecutable(t, home, "claude", "#!/bin/sh\nexit 0\n"))
	t.Cleanup(func() {
		if had {
			binCache.Store("claude", prev)
		} else {
			binCache.Delete("claude")
		}
	})
	ready, prompted := make(chan struct{}), make(chan string, 2)
	sock := filepath.Join(home, "herdr.sock")
	startFakeHerdrSocket(t, sock, func(method string, p map[string]any) (any, *HerdrError, bool) {
		switch method {
		case "workspace.create":
			return map[string]any{"workspace": map[string]any{"workspace_id": "w1"}, "root_pane": map[string]any{"pane_id": "w1:p1"}}, nil, false
		case "agent.start":
			<-ready
		case "agent.prompt":
			prompted <- p["text"].(string)
		}
		return map[string]any{}, nil, false
	})
	s := &Server{herdr: newHerdr(sock, "local", home), home: home, dataDir: filepath.Join(home, ".calico")}
	srv := httptest.NewServer(apiGzip(http.HandlerFunc(s.launchAgent)))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(ready) }) // first: a stuck launch lets go
	client := &http.Client{Timeout: 10 * time.Second}
	launch := func() (*http.Response, func() map[string]any) {
		res, err := client.Post(srv.URL+"/api/agents", "application/json",
			strings.NewReader(`{"kind":"claude","name":"mine","cwd":"`+home+`","prompt":"first task","early":true}`))
		if err != nil {
			t.Fatal(err)
		}
		r := bufio.NewReader(res.Body)
		return res, func() map[string]any {
			b, err := r.ReadBytes('\n')
			var v map[string]any
			if err != nil || json.Unmarshal(b, &v) != nil {
				t.Fatalf("line %q: %v", b, err)
			}
			return v
		}
	}

	res, line := launch()
	if got := line(); res.Header.Get("Content-Type") != "application/x-ndjson" || got["pane_id"] != "w1:p1" || got["starting"] != true {
		t.Fatalf("first line = %v (%s), want the pane while the agent starts", got, res.Header.Get("Content-Type"))
	}
	ready <- struct{}{}
	if got := line(); got["pane_id"] != "w1:p1" || got["starting"] != nil || got["warning"] != nil || got["error"] != nil || <-prompted != "first task" {
		t.Fatalf("last line = %v, want the plain reply after the first task", got)
	}
	res.Body.Close()

	res, line = launch()
	line()
	res.Body.Close() // the page leaves with the pane
	ready <- struct{}{}
	select {
	case <-prompted:
	case <-time.After(10 * time.Second):
		t.Fatal("the first task went with the page")
	}
}
