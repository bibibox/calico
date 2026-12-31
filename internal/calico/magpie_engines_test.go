package calico

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// fakeMagpie answers as a Magpie listing models (GET /v1/models's data).
func fakeMagpie(t *testing.T, models ...map[string]any) string {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1":
			writeJSON(w, 200, map[string]any{"name": "magpie"})
		case "/v1/models":
			writeJSON(w, 200, map[string]any{"data": models})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	return ts.URL
}

const devboxSrc = "devbox-0123456789"

// magpiePair gives s Claude Code's own Magpie (with its credential) and a second one, Devbox.
func magpiePair(t *testing.T, s *Server) {
	t.Helper()
	own := fakeMagpie(t, map[string]any{"id": "claude/opus", "tool_call": true}, map[string]any{"id": "shared/x", "tool_call": true})
	devbox := fakeMagpie(t,
		map[string]any{"id": "gpt/sol", "display_name": "GPT Sol", "context_window": 1000000, "max_output_tokens": 64000,
			"reasoning_levels": []string{"none", "low", "high", "xhigh"}, "tool_call": true},
		map[string]any{"id": "shared/x", "tool_call": true},
		map[string]any{"id": "img/only", "tool_call": false})
	s.quotaMgr().magpieList = func() []magpieSource {
		return []magpieSource{
			{id: "claude-9876543210", name: "Magpie", baseURL: own, key: "own-secret", claudeGateway: true, loopback: true},
			{id: devboxSrc, name: "Devbox", baseURL: devbox, loopback: true},
		}
	}
}

// Every Magpie but Claude Code's own is an engine with its tool-calling
// models, each kept with that Magpie ("@<source>"); the own one's list under
// Claude Code as they are. A launch on a model that carries its Magpie gets
// the model alone and that Magpie's settings, in a file only this user reads,
// never with the own Magpie's credential, whether or not its catalog answers;
// any other model, a Vertex date included, is left as it is; a Magpie gone,
// or a launch bringing its own settings, starts nothing.
func TestMagpieEngines(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	s := &Server{home: home}
	magpiePair(t, s)
	ctx := context.Background()

	engines := s.magpieEngines(ctx)
	if len(engines) != 1 || engines[0].id != "claude-"+devboxSrc || engines[0].label != "Claude Code · Devbox" {
		t.Fatalf("engines %+v", engines)
	}
	info := engines[0].info()
	sol := "gpt/sol@" + devboxSrc
	if len(info.Models) != 2 || info.Default != sol || info.Models[1].ID != "shared/x@"+devboxSrc || info.Models[0].Label != "GPT Sol" ||
		!slices.Equal(info.Models[0].Efforts, []string{"low", "high", "xhigh"}) || info.Models[0].ContextWindow != 1000000 {
		t.Fatalf("engine catalog %+v", info.Models)
	}
	// Claude Code's own Magpie reached with another key (Codex's, say) is still its own: no engine.
	qm := s.quotaMgr()
	pair := qm.magpieList()
	again := pair[0]
	again.id, again.key, again.claudeGateway = "codex-1111111111", "codex-key", false
	qm.magpieList = func() []magpieSource { return append(slices.Clone(pair), again) }
	if engines = s.magpieEngines(ctx); len(engines) != 1 || engines[0].id != "claude-"+devboxSrc {
		t.Fatalf("own Magpie by another key: %+v", engines)
	}
	if len(qm.catalogs) != 1 || qm.catalogs[devboxSrc] == nil {
		t.Fatal("listing engines probed Claude Code's own gateway")
	}
	claude := &ModelInfo{Kind: "claude"}
	s.claudeModels(ctx, claude)
	if !slices.ContainsFunc(claude.Models, func(m ModelOpt) bool { return m.ID == "shared/x" }) ||
		slices.ContainsFunc(claude.Models, func(m ModelOpt) bool { return m.ID == sol || m.ID == "gpt/sol" }) {
		t.Fatalf("Claude Code's own catalog %+v", claude.Models)
	}

	args := must(s.claudeSettingsArgs(ctx, []string{"--model", sol}, home, false))
	if len(args) != 4 || args[1] != "gpt/sol" || args[2] != "--settings" {
		t.Fatalf("engine launch args %q", args)
	}
	if st, err := os.Stat(args[3]); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("settings file %v %v", st, err)
	}
	env := settingsEnv(t, args[3])
	if _, cleared := env["ANTHROPIC_CUSTOM_HEADERS"]; !cleared || env["ANTHROPIC_AUTH_TOKEN"] != "calico" || env["ANTHROPIC_API_KEY"] != "" ||
		env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] != "gpt/sol" || env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] != "1000000" ||
		env["CLAUDE_CODE_MAX_OUTPUT_TOKENS"] != "64000" || env["CLAUDE_CODE_MODEL_CAPABILITIES"] != "gpt/sol=effort,xhigh_effort" {
		t.Fatalf("engine env %v", env)
	}
	// A value merely naming --settings is no settings of the launch's own: its Magpie still goes along.
	asked := []string{"--model", sol, "--append-system-prompt", "Explain how --settings works"}
	if got := must(s.claudeSettingsArgs(ctx, asked, home, false)); len(got) != 6 || got[1] != "gpt/sol" || got[4] != "--settings" ||
		settingsEnv(t, got[5])["ANTHROPIC_AUTH_TOKEN"] != "calico" {
		t.Fatalf("%q became %q", asked, got)
	}
	wrapper := []string{"env", "-S", `claude --append-system-prompt "Explain how --settings works"`} // nor is a quoted word of env -S
	if got := must(s.claudeSettingsArgs(ctx, []string{"--model", sol}, home, false, wrapper...)); len(got) != 4 || got[2] != "--settings" {
		t.Fatalf("through %q: %q", wrapper, got)
	}
	hooks := maps.Clone(claudeSessionHooks)
	maps.Copy(hooks, s.claudeHubHooks(true))
	hooksOnly, _ := json.Marshal(map[string]any{"hooks": hooks})
	for _, as := range [][]string{{"--model", "claude/opus"}, {"--model", "shared/x"}, {"--model", "claude-sonnet@20241022"}} {
		if got := must(s.claudeSettingsArgs(ctx, as, home, false)); !slices.Equal(got, append(slices.Clone(as), "--settings", string(hooksOnly))) {
			t.Fatalf("%q became %q", as, got)
		}
	}
	for _, refused := range [][]string{{"--model", "gpt/sol@gone-0123456789"}, {"--model", sol, "--settings", "team.json"}} {
		if got, err := s.claudeSettingsArgs(ctx, refused, home, false); err == nil {
			t.Fatalf("%q started as %q", refused, got)
		}
	}

	// Its Magpie not answering: the session still goes there, never elsewhere.
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	cold := &Server{home: t.TempDir()}
	cold.quotaMgr().magpieList = func() []magpieSource {
		return []magpieSource{{id: devboxSrc, name: "Devbox", baseURL: down.URL, loopback: true}}
	}
	args = must(cold.claudeSettingsArgs(ctx, []string{"--model", sol}, home, false))
	if env := settingsEnv(t, args[3]); args[1] != "gpt/sol" || env["ANTHROPIC_BASE_URL"] != down.URL || env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] != "" {
		t.Fatalf("with its catalog unknown: %q %v", args, env)
	}
}

func settingsEnv(t *testing.T, path string) map[string]string {
	t.Helper()
	var settings struct {
		Env map[string]string `json:"env"`
	}
	b, _ := os.ReadFile(path)
	if json.Unmarshal(b, &settings) != nil {
		t.Fatalf("settings %s", b)
	}
	return settings.Env
}

// The new-session page lists the engine and starts it as Claude Code on the
// engine's model, its own default when none is picked, kept with its Magpie
// under the engine's id for the next session; a model the engine lacks starts
// nothing.
func TestMagpieEngineLaunch(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	fakeAgentBins(t, "claude")
	h := newTestAPIHub(t, "hub")
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(h.dir, ".claude"))
	magpiePair(t, h.srv)
	var mu sync.Mutex
	var started []string
	claude := fakeClaudeStdin(t)
	var input <-chan string
	startFakeHerdrSocket(t, filepath.Join(h.dir, "herdr.sock"), func(method string, p map[string]any) (any, *HerdrError, bool) {
		mu.Lock()
		defer mu.Unlock()
		switch method {
		case "workspace.create":
			return map[string]any{"workspace": map[string]any{"workspace_id": "w1"}, "root_pane": map[string]any{"pane_id": "w1:p1"}}, nil, false
		case "agent.start":
			for _, a := range p["args"].([]any) {
				started = append(started, a.(string))
			}
		case "pane.send_input":
			args, stdin, err := claude(h.srv, p)
			if err != nil {
				return nil, &HerdrError{Code: "failed", Message: err.Error()}, false
			}
			started, input = args, stdin
		case "agent.get":
			return fakeClaudeAgent(claudeSessionArg(started)), nil, false
		}
		return map[string]any{}, nil, false
	})
	engine, sol := "claude-"+devboxSrc, "gpt/sol@"+devboxSrc

	resp, raw := h.doOwner(http.MethodGet, "/api/super/launch-prefs", nil)
	var prefs struct {
		Engines []map[string]string                  `json:"engines"`
		Actions map[string]map[string]*launchActions `json:"actions"`
	}
	if json.Unmarshal(raw, &prefs) != nil || resp.StatusCode != 200 || len(prefs.Engines) != 1 || prefs.Engines[0]["id"] != engine ||
		prefs.Actions[""][engine] == nil || !prefs.Actions[""][engine].Model {
		t.Fatalf("launch prefs %s", raw)
	}
	resp, raw = h.doOwner(http.MethodGet, "/api/models?kind="+engine, nil)
	var info ModelInfo
	if json.Unmarshal(raw, &info) != nil || resp.StatusCode != 200 || info.Default != sol {
		t.Fatalf("engine models %s", raw)
	}

	if resp, raw = h.doOwner(http.MethodPost, projectLaunchAPI, withLaunch(projectLaunchBody("", engine, "", "", "~"), "prompt", "hi")); resp.StatusCode != 200 {
		t.Fatalf("engine launch %d %s", resp.StatusCode, raw)
	}
	mu.Lock()
	args, stdin := slices.Clone(started), input
	mu.Unlock()
	i := slices.Index(args, "--model")
	if i < 0 || args[i+1] != "gpt/sol" || !slices.Contains(args, "--settings") || stdin == nil || <-stdin != "hi" {
		t.Fatalf("engine started with %q", args)
	}
	var kind string
	if err := h.srv.sup.db.QueryRow(`SELECT kind FROM project_launches`).Scan(&kind); err != nil || kind != "claude" {
		t.Fatalf("recorded as %q %v", kind, err)
	}
	if models, _ := loadLaunchModels(h.srv.sup.db); !hasLaunchModel(models, "", engine, sol, "") {
		t.Fatalf("remembered %v", models)
	}
	body := withLaunch(projectLaunchBody("", engine, "", "", "~"), "model", "claude/opus", "prompt", "hi")
	if resp, _ = h.doOwner(http.MethodPost, projectLaunchAPI, body); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("a model the engine lacks: %d", resp.StatusCode)
	}
}
