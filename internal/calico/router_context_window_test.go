package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func writeTestClaudeTranscriptUsage(t *testing.T, home, routerDir, sessionID string, inputTokens, cacheRead, outputTokens int) string {
	t.Helper()
	slug := strings.NewReplacer("/", "-", "_", "-").Replace(routerDir)
	projDir := filepath.Join(home, ".claude", "projects", slug)
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatalf("mkdir claude project dir: %v", err)
	}
	path := filepath.Join(projDir, sessionID+".jsonl")
	line := fmt.Sprintf(`{"type":"assistant","message":{"usage":{"input_tokens":%d,"cache_read_input_tokens":%d,"output_tokens":%d}}}`+"\n",
		inputTokens, cacheRead, outputTokens)
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatalf("write claude transcript: %v", err)
	}
	usageCache.Lock() // rewritten at the same size within one tick of the file clock, it would read as unchanged
	delete(usageCache.m, path)
	usageCache.Unlock()
	return path
}

func startMockProcessInfoHerdr(t *testing.T, handler func(method string, params map[string]any) (any, *HerdrError)) *Herdr {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "herdr.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				sc := bufio.NewScanner(conn)
				sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
				for sc.Scan() {
					var req struct {
						ID     string         `json:"id"`
						Method string         `json:"method"`
						Params map[string]any `json:"params"`
					}
					if json.Unmarshal(sc.Bytes(), &req) != nil {
						continue
					}
					res, herr := handler(req.Method, req.Params)
					resp := map[string]any{"id": req.ID}
					if herr != nil {
						resp["error"] = herr
					} else {
						resp["result"] = res
					}
					b, _ := json.Marshal(resp)
					_, _ = conn.Write(append(b, '\n'))
				}
			}(c)
		}
	}()
	return newHerdr(sock, "test-host", t.TempDir())
}

func writeTestBridgePluginManifest(t *testing.T, calicoDir, id string, manifest map[string]any) {
	t.Helper()
	pdir := filepath.Join(calicoDir, "plugins", id)
	if err := os.MkdirAll(pdir, 0o700); err != nil {
		t.Fatalf("mkdir plugin %s: %v", id, err)
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatalf("marshal plugin %s: %v", id, err)
	}
	if err := os.WriteFile(filepath.Join(pdir, "plugin.json"), raw, 0o600); err != nil {
		t.Fatalf("write plugin.json %s: %v", id, err)
	}
}

func TestRouterContextWindowNativeEnginesAndValidation(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CLAUDE_CODE_MAX_CONTEXT_TOKENS", "")
	t.Setenv("CLAUDE_CODE_AUTO_COMPACT_WINDOW", "")
	t.Setenv("CALICO_CONTEXT_WINDOW", "")
	t.Setenv("CALICO_AUTO_COMPACT_WINDOW", "")
	t.Setenv("ANTHROPIC_MODEL", "")

	srv, sp := newHandoverTestSuper(t)
	srv.dataDir = sp.dir

	// 1) Native claude defaults to 200K.
	sp.st.Settings.RouterKind = "claude"
	if got := sp.routerWindowLocked(); got != 200000 {
		t.Fatalf("native claude default window = %d, want 200000", got)
	}

	// 2) Native claude with BOTH CLAUDE_CODE_MAX_CONTEXT_TOKENS and CLAUDE_CODE_AUTO_COMPACT_WINDOW:
	// MAX_CONTEXT_TOKENS wins as the context window denominator while AUTO_COMPACT is preserved separately.
	claudeDir := filepath.Join(srv.home, ".claude")
	if err := os.MkdirAll(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claudeDir, "settings.json"), []byte(`{
		"env": {
			"CLAUDE_CODE_MAX_CONTEXT_TOKENS": "512000",
			"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "409600"
		}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	spec := srv.claudeWindowSpec(nil)
	if spec.ContextWindow != 512000 || spec.AutoCompactWindow != 409600 || spec.effectiveWindow() != 512000 {
		t.Fatalf("claudeWindowSpec(max+compact) = %+v, want {512000 409600}", spec)
	}
	if got := sp.routerWindowLocked(); got != 512000 {
		t.Fatalf("native claude routerWindowLocked = %d, want 512000", got)
	}

	// 3) Backwards compatibility: ONLY CLAUDE_CODE_AUTO_COMPACT_WINDOW falls back as effective window.
	if err := os.WriteFile(filepath.Join(claudeDir, "settings.json"), []byte(`{
		"env": {
			"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "180000"
		}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	spec = srv.claudeWindowSpec(nil)
	if spec.effectiveWindow() != 180000 || spec.effectiveAutoCompact() != 0 {
		t.Fatalf("claudeWindowSpec(compact-only) = %+v, want effectiveWindow=180000 effectiveAutoCompact=0", spec)
	}

	// 4) Native claude [1m] model resolves to 1M when env vars are absent.
	if err := os.WriteFile(filepath.Join(claudeDir, "settings.json"), []byte(`{"model":"claude-sonnet-4[1m]"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := sp.routerWindowLocked(); got != 1000000 {
		t.Fatalf("native claude [1m] window = %d, want 1000000", got)
	}

	// 5) EngineLaunchOverride explicit context_window and env fallback override native claude settings.
	wrapper := filepath.Join(sp.dir, "custom-claude-launcher")
	if err := writeExecFile(wrapper, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	sp.st.Settings.EngineOverrides = map[string]EngineLaunchOverride{
		"claude": {
			Command:           wrapper,
			ContextWindow:     384000,
			AutoCompactWindow: 300000,
		},
	}
	if got := sp.routerWindowLocked(); got != 384000 {
		t.Fatalf("engine override explicit context_window = %d, want 384000", got)
	}
	sp.st.Settings.EngineOverrides = map[string]EngineLaunchOverride{
		"claude": {
			Command: wrapper,
			Env:     map[string]string{"CLAUDE_CODE_MAX_CONTEXT_TOKENS": "256000"},
		},
	}
	if got := sp.routerWindowLocked(); got != 256000 {
		t.Fatalf("engine override env context_window = %d, want 256000", got)
	}
	sp.st.Settings.EngineOverrides = nil

	// 6) Codex transcript keeps explicit model_context_window; falls back only when omitted.
	cxWithWin := filepath.Join(sp.dir, "codex-explicit-win.jsonl")
	if err := os.WriteFile(cxWithWin, []byte(`{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"total_tokens":42000},"model_context_window":400000}}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if u := contextUsage(cxWithWin, "codex", 512000); u.Used != 42000 || u.Window != 400000 {
		t.Fatalf("codex explicit window = %+v, want Used=42000 Window=400000", u)
	}
	cxNoWin := filepath.Join(sp.dir, "codex-no-win.jsonl")
	if err := os.WriteFile(cxNoWin, []byte(`{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"total_tokens":42000}}}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if u := contextUsage(cxNoWin, "codex", 512000); u.Used != 42000 || u.Window != 512000 {
		t.Fatalf("codex fallback window = %+v, want Used=42000 Window=512000", u)
	}

	// 7) Validation guardrails reject out-of-range or inverted context_window / auto_compact_window.
	if err := validateOptionalContextWindows(1000, 0); err == nil {
		t.Fatal("expected context_window < 8000 to fail validation")
	}
	if err := validateOptionalContextWindows(0, -100); err == nil {
		t.Fatal("expected negative auto_compact_window to fail validation")
	}
	if err := validateOptionalContextWindows(200000, 250000); err == nil {
		t.Fatal("expected auto_compact_window > context_window to fail validation")
	}
	if _, err := normalizeAndValidateEngineOverrides(map[string]EngineLaunchOverride{
		"claude": {Command: wrapper, ContextWindow: 500},
	}); err == nil {
		t.Fatal("expected invalid EngineLaunchOverride context_window to fail validation")
	}
	if _, err := normalizeAndValidateEngineOverrides(map[string]EngineLaunchOverride{
		"claude": {Command: "", ContextWindow: 512000},
	}); err == nil {
		t.Fatal("expected EngineLaunchOverride with empty command and non-zero context_window to fail validation")
	}
}

func TestRouterContextWindowDeclaredPluginManifestPerModelAndStatus(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CLAUDE_CODE_MAX_CONTEXT_TOKENS", "")
	t.Setenv("CLAUDE_CODE_AUTO_COMPACT_WINDOW", "")
	t.Setenv("ANTHROPIC_MODEL", "")

	srv, sp := newHandoverTestSuper(t)
	srv.dataDir = sp.dir

	// Put a 1M setting in ~/.claude/settings.json to ensure standalone detect_as=claude plugins never bleed it.
	if err := os.MkdirAll(filepath.Join(srv.home, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srv.home, ".claude", "settings.json"), []byte(`{"model":"claude-opus-4[1m]"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	wrapper := filepath.Join(sp.dir, "proxy-bin")
	if err := writeExecFile(wrapper, []byte(`#!/bin/sh
if [ "$1" = "--models" ]; then
  echo '{"models":[{"id":"dyn-small","context_window":128000},{"id":"dyn-large","contextWindow":512000,"autoCompactWindow":409600}],"default_model":"dyn-large","context_window":256000}'
  exit 0
fi
exit 0
`), 0o700); err != nil {
		t.Fatal(err)
	}

	// Plugin A: manifest-level context_window + per-model overrides.
	writeTestBridgePluginManifest(t, sp.dir, "declared-proxy", map[string]any{
		"id":                  "declared-proxy",
		"name":                "Declared Proxy",
		"description":         "Bridge plugin declaring context_window",
		"kind":                "bridge",
		"version":             "1.0.0",
		"context_window":      512000,
		"auto_compact_window": 409600,
		"agent": map[string]any{
			"protocol":      "tui",
			"detect_as":     "claude",
			"command":       wrapper,
			"default_model": "model-default",
			"models": []any{
				map[string]any{"id": "model-default"},
				map[string]any{"id": "model-small", "context_window": 128000},
				map[string]any{"id": "model-1m", "context_window": 1000000, "auto_compact_window": 800000},
			},
		},
	})

	// Plugin B: dynamic models_command reporting per-model context windows.
	writeTestBridgePluginManifest(t, sp.dir, "dyn-models-proxy", map[string]any{
		"id":          "dyn-models-proxy",
		"name":        "Dynamic Models Proxy",
		"description": "Bridge plugin with dynamic models_command windows",
		"kind":        "bridge",
		"version":     "1.0.0",
		"agent": map[string]any{
			"protocol":       "tui",
			"detect_as":      "claude",
			"command":        wrapper,
			"models_command": []string{"--models"},
		},
	})

	// Plugin C: status_cmd reporting launch.env CLAUDE_CODE_MAX_CONTEXT_TOKENS.
	statusScript := filepath.Join(sp.dir, "status-proxy.sh")
	if err := writeExecFile(statusScript, []byte(`#!/bin/sh
echo '{"state":"ready","summary":"ok","launch":{"env":{"CLAUDE_CODE_MAX_CONTEXT_TOKENS":"384000","CLAUDE_CODE_AUTO_COMPACT_WINDOW":"307200"}}}'
`), 0o700); err != nil {
		t.Fatal(err)
	}
	writeTestBridgePluginManifest(t, sp.dir, "status-env-proxy", map[string]any{
		"id":          "status-env-proxy",
		"name":        "Status Env Proxy",
		"description": "Bridge plugin reporting window via status_cmd",
		"kind":        "bridge",
		"version":     "1.0.0",
		"status_cmd":  []string{statusScript},
		"agent": map[string]any{
			"protocol":  "tui",
			"detect_as": "claude",
			"command":   wrapper,
		},
	})

	// Plugin D: bare detect_as=claude proxy with NO window declarations (must stay 200K, never bleed ~/.claude 1M).
	writeTestBridgePluginManifest(t, sp.dir, "bare-proxy", map[string]any{
		"id":          "bare-proxy",
		"name":        "Bare Proxy",
		"description": "Bridge plugin without window hints",
		"kind":        "bridge",
		"version":     "1.0.0",
		"agent": map[string]any{
			"protocol":  "tui",
			"detect_as": "claude",
			"command":   wrapper,
		},
	})

	// Verify GET /api/agent-plugins exposes context_window & auto_compact_window.
	rec := httptest.NewRecorder()
	srv.listAgentPlugins(rec, httptest.NewRequest(http.MethodGet, "/api/agent-plugins", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/agent-plugins status=%d body=%s", rec.Code, rec.Body.String())
	}
	var apResp struct {
		Plugins []AgentPluginView `json:"plugins"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &apResp); err != nil {
		t.Fatal(err)
	}
	foundDeclared := false
	for _, p := range apResp.Plugins {
		if p.ID == "declared-proxy" {
			foundDeclared = true
			if p.ContextWindow != 512000 || p.AutoCompactWindow != 409600 {
				t.Fatalf("declared-proxy view = %+v, want context_window=512000 auto_compact_window=409600", p)
			}
		}
	}
	if !foundDeclared {
		t.Fatalf("declared-proxy missing from /api/agent-plugins: %+v", apResp.Plugins)
	}

	// Check manifest & per-model precedence on declared-proxy.
	sp.st.Settings.RouterKind = "declared-proxy"
	sp.st.Settings.RouterModel = "model-default"
	if got := sp.routerWindowLocked(); got != 512000 {
		t.Fatalf("declared-proxy default model window = %d, want 512000", got)
	}
	sp.st.Settings.RouterModel = "model-small"
	if got := sp.routerWindowLocked(); got != 128000 {
		t.Fatalf("declared-proxy model-small window = %d, want 128000", got)
	}
	sp.st.Settings.RouterModel = "model-1m"
	if got := sp.routerWindowLocked(); got != 1000000 {
		t.Fatalf("declared-proxy model-1m window = %d, want 1000000", got)
	}

	// Check dynamic models_command cache integration.
	dynSpec := srv.localStandalonePlugin("dyn-models-proxy")
	if dynSpec == nil {
		t.Fatal("expected dyn-models-proxy spec")
	}
	info := srv.probeModels(context.Background(), dynSpec.ID, dynSpec)
	if info.ContextWindow != 256000 || len(info.Models) != 2 {
		t.Fatalf("probeModels(dyn-models-proxy) = %+v", info)
	}
	modelCache.Lock()
	modelCache.m["plugin:"+dynSpec.fingerprint()] = modelMark{at: time.Now(), info: info}
	modelCache.Unlock()
	t.Cleanup(func() {
		modelCache.Lock()
		delete(modelCache.m, "plugin:"+dynSpec.fingerprint())
		modelCache.Unlock()
	})
	sp.st.Settings.RouterKind = "dyn-models-proxy"
	sp.st.Settings.RouterModel = ""
	if got := sp.routerWindowLocked(); got != 512000 {
		t.Fatalf("dyn-models-proxy default model window = %d, want 512000", got)
	}
	sp.st.Settings.RouterModel = "dyn-small"
	if got := sp.routerWindowLocked(); got != 128000 {
		t.Fatalf("dyn-models-proxy dyn-small window = %d, want 128000", got)
	}
	sp.st.Settings.RouterModel = "unlisted-model"
	if got := sp.routerWindowLocked(); got != 256000 {
		t.Fatalf("dyn-models-proxy catalog fallback window = %d, want 256000", got)
	}

	// Check status_cmd launch.env cache integration via LocalPluginManager.
	pm := newLocalPluginManager(sp.dir, srv.home, nil, nil, nil)
	sp.plugins = pm
	_ = pm.List(context.Background(), true)
	sp.st.Settings.RouterKind = "status-env-proxy"
	sp.st.Settings.RouterModel = ""
	if got := sp.routerWindowLocked(); got != 384000 {
		t.Fatalf("status-env-proxy window = %d, want 384000", got)
	}

	// Bare detect_as=claude proxy must NOT bleed ~/.claude/settings.json 1M.
	sp.st.Settings.RouterKind = "bare-proxy"
	sp.st.Settings.RouterModel = "team-model-v1"
	if got := sp.routerWindowLocked(); got != 200000 {
		t.Fatalf("bare-proxy window = %d, want 200000 (must not bleed ~/.claude/settings.json)", got)
	}

	// Invalid context_window in plugin manifest is rejected by validateManifest.
	badManifest := LocalPluginManifest{
		ID:            "bad-win-plugin",
		Name:          "Bad Window",
		Description:   "Invalid window test",
		Kind:          "bridge",
		Version:       "1.0.0",
		ContextWindow: 500,
	}
	if err := validateLocalPluginManifest(&badManifest, "bad-win-plugin"); err == nil {
		t.Fatal("expected validateLocalPluginManifest to reject context_window < 8000")
	}
}

func TestRouterContextWindowLiveProxyProcessEnvAndSettings(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CLAUDE_CODE_MAX_CONTEXT_TOKENS", "")
	t.Setenv("CLAUDE_CODE_AUTO_COMPACT_WINDOW", "")
	t.Setenv("ANTHROPIC_MODEL", "")

	origReadEnv := readProcessEnvFn
	t.Cleanup(func() { readProcessEnvFn = origReadEnv })

	srv, sp := newHandoverTestSuper(t)
	srv.dataDir = sp.dir

	wrapper := filepath.Join(sp.dir, "launch-proxy")
	if err := writeExecFile(wrapper, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeTestBridgePluginManifest(t, sp.dir, "proxy-claude", map[string]any{
		"id":          "proxy-claude",
		"name":        "Proxy Claude",
		"description": "TUI proxy plugin launching Claude Code with custom context env",
		"kind":        "bridge",
		"version":     "0.1.0",
		"agent": map[string]any{
			"protocol":  "tui",
			"detect_as": "claude",
			"command":   wrapper,
			"args":      []string{"claude"},
		},
	})

	settingsFile := filepath.Join(sp.dir, "proxy-claude-settings.json")
	if err := os.WriteFile(settingsFile, []byte(`{
		"env": {
			"CLAUDE_CODE_MAX_CONTEXT_TOKENS": "512000",
			"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "409600"
		},
		"model": "team-plan:custom-model"
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var mockEnv map[string]string
	var mockEnvErr error
	readProcessEnvFn = func(pid int) (map[string]string, error) {
		mu.Lock()
		defer mu.Unlock()
		if mockEnvErr != nil {
			return nil, mockEnvErr
		}
		return cloneStringMap(mockEnv), nil
	}

	var procInfoCalls atomic.Int32
	srv.herdr = startMockProcessInfoHerdr(t, func(method string, params map[string]any) (any, *HerdrError) {
		if method == "pane.process_info" {
			procInfoCalls.Add(1)
			return map[string]any{
				"process_info": map[string]any{
					"pane_id":                     params["pane_id"],
					"shell_pid":                   1000,
					"foreground_process_group_id": 2001,
					"foreground_processes": []any{
						map[string]any{
							"pid":  2002,
							"name": "mcp-helper",
							"argv": []string{"mcp-helper", "serve"},
							"cwd":  sp.routerDir(),
						},
						map[string]any{
							"pid":  2001,
							"name": "claude",
							"argv": []string{"/usr/local/bin/claude", "--settings", settingsFile, "--model", "team-plan:custom-model", "--dangerously-skip-permissions"},
							"cwd":  sp.routerDir(),
						},
					},
				},
			}, nil
		}
		return map[string]any{}, nil
	})

	sp.st.Settings.RouterKind = "proxy-claude"
	sp.st.Settings.RouterModel = "team-plan:custom-model"
	sp.setRouterLaunch(routerLaunchOf(sp.st.Settings))

	sessID := "sess-proxy-512k"
	writeTestClaudeTranscriptUsage(t, srv.home, sp.routerDir(), sessID, 1000, 76000, 863) // 77,863 tokens

	// Case A: /proc/<pid>/environ reports 512000 + 409600.
	mu.Lock()
	mockEnv = map[string]string{
		"CLAUDE_CODE_MAX_CONTEXT_TOKENS":  "512000",
		"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "409600",
	}
	mockEnvErr = nil
	mu.Unlock()

	now := time.Now()
	live := map[string]liveAgent{
		routerName: {Pane: "w1:p1", Kind: "claude", Status: "done", Session: sessID},
	}
	sp.checkHandoverAt(context.Background(), live, false, now)

	if sp.routerUsage.Used != 77863 || sp.routerUsage.Window != 512000 || sp.routerUsage.AutoCompactWindow != 409600 || sp.routerUsage.Pct() != 15 {
		t.Fatalf("Case A routerUsage = %+v (pct=%d), want Used=77863 Window=512000 AutoCompact=409600 Pct=15", sp.routerUsage, sp.routerUsage.Pct())
	}
	view := srv.superStateWithLive(live)
	if view.Router.Context != 15 || view.Router.ContextUsed != 77863 || view.Router.ContextWindow != 512000 {
		t.Fatalf("Case A /api/super router view = %+v, want context=15 context_used=77863 context_window=512000", view.Router)
	}
	if procInfoCalls.Load() != 1 {
		t.Fatalf("Case A procInfoCalls = %d, want 1", procInfoCalls.Load())
	}
	// Second tick reuses bound routerCanonicalState without re-calling pane.process_info.
	sp.checkHandoverAt(context.Background(), live, false, now.Add(2*time.Second))
	if procInfoCalls.Load() != 1 {
		t.Fatalf("second tick should reuse persisted canonical window; procInfoCalls = %d, want 1", procInfoCalls.Load())
	}

	// Case B: Runtime process env overrides stale --settings file (128K env vs 512K/409.6K file) without bleeding stale auto-compact.
	sp.mu.Lock()
	sp.setRouterCanonicalLocked(nil)
	sp.routerWindowProbe = nil
	sp.mu.Unlock()
	mu.Lock()
	mockEnv = map[string]string{"CLAUDE_CODE_MAX_CONTEXT_TOKENS": "128000"}
	mockEnvErr = nil
	mu.Unlock()
	liveB := map[string]liveAgent{
		routerName: {Pane: "w2:p1", Kind: "claude", Status: "done", Session: sessID},
	}
	winB := sp.resolveRouterWindow(context.Background(), liveB[routerName], now)
	if winB.ContextWindow != 128000 || winB.AutoCompactWindow != 0 {
		t.Fatalf("Case B env override window = %+v, want {128000 0}", winB)
	}

	// Case C: Cross-platform fallback when /proc/<pid>/environ is unavailable (e.g. macOS) reads --settings JSON from argv.
	sp.mu.Lock()
	sp.setRouterCanonicalLocked(nil)
	sp.routerWindowProbe = nil
	sp.mu.Unlock()
	mu.Lock()
	mockEnv = nil
	mockEnvErr = os.ErrNotExist
	mu.Unlock()
	liveC := map[string]liveAgent{
		routerName: {Pane: "w3:p1", Kind: "claude", Status: "done", Session: sessID},
	}
	winC := sp.resolveRouterWindow(context.Background(), liveC[routerName], now)
	if winC.ContextWindow != 512000 || winC.AutoCompactWindow != 409600 {
		t.Fatalf("Case C --settings argv fallback = %+v, want {512000 409600}", winC)
	}

	// Case D: Inline --settings JSON and Codex -c model_context_window parsing.
	inlineSpec := extractProcessArgvContextWindow([]string{
		"claude", `--settings={"env":{"CLAUDE_CODE_MAX_CONTEXT_TOKENS":"320000"}}`,
	}, "", srv.home)
	if inlineSpec.ContextWindow != 320000 {
		t.Fatalf("inline --settings spec = %+v, want 320000", inlineSpec)
	}
	codexSpec := extractProcessArgvContextWindow([]string{
		"codex", "-c", "model_context_window=512000", "--config=model_auto_compact_token_limit=409600",
	}, "", srv.home)
	if codexSpec.ContextWindow != 512000 || codexSpec.AutoCompactWindow != 409600 {
		t.Fatalf("codex -c argv spec = %+v, want {512000 409600}", codexSpec)
	}

	// Case E: Launch-time resolveLaunchedRouterWindow captures process window directly on fresh pane.
	mu.Lock()
	mockEnv = map[string]string{
		"CLAUDE_CODE_MAX_CONTEXT_TOKENS":  "512000",
		"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "409600",
	}
	mockEnvErr = nil
	mu.Unlock()
	lwin, fromProc := sp.resolveLaunchedRouterWindow(context.Background(), "w4:p1", "proxy-claude", sp.st.Settings)
	if !fromProc || lwin.ContextWindow != 512000 || lwin.AutoCompactWindow != 409600 {
		t.Fatalf("resolveLaunchedRouterWindow = (%+v, fromProc=%v), want ({512000 409600}, true)", lwin, fromProc)
	}
}

// A claude router's window is Claude Code's status-line report from this run,
// over a persisted or default one, keeping its auto-compact threshold; an
// earlier run's report, or another engine's router, goes as before.
func TestRouterContextWindowClaudeStatusLineReport(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CLAUDE_CODE_MAX_CONTEXT_TOKENS", "")
	t.Setenv("CLAUDE_CODE_AUTO_COMPACT_WINDOW", "")
	t.Setenv("ANTHROPIC_MODEL", "")

	srv, sp := newHandoverTestSuper(t)
	srv.dataDir = sp.dir
	srv.herdr = startMockProcessInfoHerdr(t, func(string, map[string]any) (any, *HerdrError) { return map[string]any{}, nil })
	sp.st.Settings.RouterKind = "claude"
	sp.setRouterLaunch(routerLaunchOf(sp.st.Settings))
	writeTestClaudeTranscriptUsage(t, srv.home, sp.routerDir(), statusLineSess, 1000, 249000, 0) // 250K

	ctx, launched := context.Background(), time.Now()
	launch := func(kind string, win contextWindowSpec) {
		sp.mu.Lock()
		sp.recordCanonicalRouterLaunchWithWindowLocked("w1:p1", kind, statusLineSess, win, launched, launched)
		sp.mu.Unlock()
	}
	report := func(at time.Time) {
		t.Helper()
		runStatusLine([]string{srv.statusLineDir()}, strings.NewReader(statusLineJSON(statusLineSess, 300000, "30")))
		if err := os.Chtimes(filepath.Join(srv.statusLineDir(), statusLineSess+".json"), at, at); err != nil {
			t.Fatal(err)
		}
	}
	live := map[string]liveAgent{routerName: {Pane: "w1:p1", Kind: "claude", Status: "done", Session: statusLineSess}}
	resolve := func() contextWindowSpec { return sp.resolveRouterWindow(ctx, live[routerName], launched) }

	launch("claude", contextWindowSpec{})
	if got := resolve(); got != (contextWindowSpec{ContextWindow: 200000}) {
		t.Fatalf("no report yet = %+v, want the 200K default", got)
	}
	report(launched.Add(time.Second))
	if got := resolve(); got != (contextWindowSpec{ContextWindow: 1000000}) {
		t.Fatalf("this run's report = %+v, want Claude's 1M", got)
	}
	sp.checkHandoverAt(ctx, live, false, launched.Add(time.Second))
	if v := srv.superStateWithLive(live); sp.handover != nil || v.Router.ContextWindow != 1000000 || v.Router.ContextUsed != 250000 || v.Router.Context != 25 {
		t.Fatalf("/api/super router = %+v handover=%+v, want 250K of 1M and no handover", v.Router, sp.handover)
	}

	launch("claude", contextWindowSpec{ContextWindow: 512000, AutoCompactWindow: 409600})
	report(launched.Add(time.Second))
	if got := resolve(); got != (contextWindowSpec{ContextWindow: 1000000, AutoCompactWindow: 409600}) {
		t.Fatalf("report over a persisted window = %+v, want {1000000 409600}", got)
	}
	report(launched.Add(-time.Second))
	if got := resolve(); got != (contextWindowSpec{ContextWindow: 512000, AutoCompactWindow: 409600}) {
		t.Fatalf("an earlier run's report = %+v, want the persisted {512000 409600}", got)
	}

	sp.st.Settings.RouterKind = "codex"
	sp.setRouterLaunch(routerLaunchOf(sp.st.Settings))
	launch("codex", contextWindowSpec{})
	report(launched.Add(time.Second))
	codex := liveAgent{Pane: "w1:p1", Kind: "codex", Status: "done", Session: statusLineSess}
	if got := sp.resolveRouterWindow(ctx, codex, launched); got != (contextWindowSpec{ContextWindow: 200000}) {
		t.Fatalf("codex router = %+v, want its own 200K default", got)
	}
}

// Claude can report the router's window while the launch is still settling,
// before Calico records it: that report is this run's, and /api/super shows
// Claude's window before any handover tick too.
func TestRouterLaunchKeepsStartupStatusLineReport(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, ".claude"))
	prev, had := binCache.Load("claude")
	binCache.Store("claude", writeExecutable(t, dir, "claude", "#!/bin/sh\nexit 0\n"))
	t.Cleanup(func() {
		if had {
			binCache.Store("claude", prev)
		} else {
			binCache.Delete("claude")
		}
	})
	mock := newRaceMockHerdr(nil)
	srv, sp := newRaceTestSuper(t, dir, mock)
	sp.mu.Lock()
	sp.st.Settings.RouterKind, sp.st.Settings.RouterModel = "claude", ""
	sp.mu.Unlock()
	reports := srv.statusLineDir()
	mock.onStart = func(kind string, args []string) {
		sess := explicitSessionArg(kind, args)
		runStatusLine([]string{reports}, strings.NewReader(statusLineJSON(sess, 160000, "16")))
		now := time.Now() // exactly now, whatever the filesystem's timestamp granularity
		_ = os.Chtimes(filepath.Join(reports, sess+".json"), now, now)
	}

	wakeRouterAndWait(t, sp)

	panes, _, _ := mock.snapshot()
	var router *raceMockPane
	for i := range panes {
		if panes[i].name == routerName {
			router = &panes[i]
		}
	}
	if router == nil || !uuidRe.MatchString(router.sess) {
		t.Fatalf("no claude router started: %+v", panes)
	}
	live := map[string]liveAgent{routerName: {Pane: router.paneID, Kind: "claude", Status: "idle", Session: router.sess}}
	if v := srv.superStateWithLive(live); v.Router.ContextWindow != 1000000 {
		t.Fatalf("/api/super before the first tick: window %d, want Claude's 1M", v.Router.ContextWindow)
	}
	if got := sp.resolveRouterWindow(context.Background(), live[routerName], sp.now()); got != (contextWindowSpec{ContextWindow: 1000000}) {
		t.Fatalf("window = %+v, want Claude's 1M", got)
	}
}

func TestRouterContextWindowHandoverThresholds(t *testing.T) {
	t.Parallel()

	// 1) 512K window with 409.6K auto-compact and default 75% rotate threshold:
	// default 272K anti-rot soft ceiling triggers at 272K; when soft ceiling is
	// disabled (maxTokens=0), safe auto-compact headroom clamps at 335,872 (82% of 409.6K)
	// well before Claude Code's observed 373K-383K in-turn auto-compact trigger.
	if ok, _ := shouldRotateForSize(ctxUsage{Used: 120000, Window: 512000, AutoCompactWindow: 409600}, defaultRotatePct); ok {
		t.Fatal("120K / 512K must not rotate")
	}
	if ok, _ := shouldRotateForSize(ctxUsage{Used: 271999, Window: 512000, AutoCompactWindow: 409600}, defaultRotatePct); ok {
		t.Fatal("271999 / 512K should not rotate before 272K soft cap")
	}
	if ok, why := shouldRotateForSize(ctxUsage{Used: 272000, Window: 512000, AutoCompactWindow: 409600}, defaultRotatePct); !ok || why != "tokens" {
		t.Fatalf("272000 / 512K = (%v, %q), want (true, tokens)", ok, why)
	}
	if ok, _ := shouldRotateForSizeWithCap(ctxUsage{Used: 335871, Window: 512000, AutoCompactWindow: 409600}, defaultRotatePct, 0); ok {
		t.Fatal("335871 / 512K (soft cap off) should not rotate before safe auto-compact 335872")
	}
	if ok, why := shouldRotateForSizeWithCap(ctxUsage{Used: 335872, Window: 512000, AutoCompactWindow: 409600}, defaultRotatePct, 0); !ok || why != "tokens" {
		t.Fatalf("335872 / 512K (soft cap off) = (%v, %q), want (true, tokens)", ok, why)
	}
	if ok, why := shouldRotateForSizeWithCap(ctxUsage{Used: 335872, Window: 512000, AutoCompactWindow: 409600}, 85, 0); !ok || why != "tokens" {
		t.Fatalf("335872 / 512K at 85%% (autoCompact=409600, soft cap off) = (%v, %q), want (true, tokens)", ok, why)
	}

	// 2) AutoCompactWindow applies safety headroom (min(82%, -50K) with 70% floor for small windows).
	if ok, _ := shouldRotateForSize(ctxUsage{Used: 69999, Window: 200000, AutoCompactWindow: 100000}, defaultRotatePct); ok {
		t.Fatal("69999 / 200K (autoCompact=100K, safe=70K) must not rotate early")
	}
	if ok, why := shouldRotateForSize(ctxUsage{Used: 70000, Window: 200000, AutoCompactWindow: 100000}, defaultRotatePct); !ok || why != "tokens" {
		t.Fatalf("70000 / 200K (autoCompact=100K) = (%v, %q), want (true, tokens)", ok, why)
	}
	if ok, _ := shouldRotateForSize(ctxUsage{Used: 149999, Window: 512000, AutoCompactWindow: 200000}, defaultRotatePct); ok {
		t.Fatal("149999 / 512K (autoCompact=200K, safe=150K) must not rotate early")
	}
	if ok, why := shouldRotateForSize(ctxUsage{Used: 150000, Window: 512000, AutoCompactWindow: 200000}, defaultRotatePct); !ok || why != "tokens" {
		t.Fatalf("150000 / 512K (autoCompact=200K) = (%v, %q), want (true, tokens)", ok, why)
	}

	// 3) rotatePct <= 0 disables automatic handover completely.
	if ok, _ := shouldRotateForSize(ctxUsage{Used: 300000, Window: 512000, AutoCompactWindow: 100000}, 0); ok {
		t.Fatal("rotatePct=0 must disable automatic handover")
	}

	// 4) End-to-end checkHandoverAt with 512K/409.6K proxy plugin:
	//    no prompt at 252K, triggers at 273K (272K default soft cap);
	//    and with RotateMaxTokens=-1, no prompt at 330K, triggers at 336K (safe auto-compact headroom).
	srv, sp := newHandoverTestSuper(t)
	srv.dataDir = sp.dir
	wrapper := filepath.Join(sp.dir, "launch-512k")
	if err := writeExecFile(wrapper, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeTestBridgePluginManifest(t, sp.dir, "proxy-512k", map[string]any{
		"id":                  "proxy-512k",
		"name":                "Proxy 512K",
		"description":         "512K proxy plugin",
		"kind":                "bridge",
		"version":             "1.0.0",
		"context_window":      512000,
		"auto_compact_window": 409600,
		"agent": map[string]any{
			"protocol":  "tui",
			"detect_as": "claude",
			"command":   wrapper,
		},
	})
	var prompted atomic.Int32
	var lastPrompt string
	var promptMu sync.Mutex
	srv.herdr = startMockProcessInfoHerdr(t, func(method string, params map[string]any) (any, *HerdrError) {
		if method == "agent.prompt" || method == "pane.send_input" {
			prompted.Add(1)
			promptMu.Lock()
			if p, ok := params["prompt"].(string); ok {
				lastPrompt = p
			} else if p, ok := params["text"].(string); ok {
				lastPrompt = p
			}
			promptMu.Unlock()
		}
		return map[string]any{}, nil
	})
	sp.st.Settings.RouterKind = "proxy-512k"
	sp.st.Settings.RotatePct = 0 // default 75% with 272K soft cap
	sp.setRouterLaunch(routerLaunchOf(sp.st.Settings))
	now := time.Now()
	sp.routerLaunchAt = now.Add(-10 * time.Minute)

	sessID := "sess-threshold-512k"
	live := map[string]liveAgent{
		routerName: {Pane: "w10:p1", Kind: "claude", Status: "idle", Session: sessID},
	}

	// 252K used -> 49% of 512K, below 272K soft cap -> NO handover.
	writeTestClaudeTranscriptUsage(t, srv.home, sp.routerDir(), sessID, 1000, 250000, 1000)
	sp.checkHandoverAt(context.Background(), live, false, now)
	if prompted.Load() != 0 || sp.handover != nil {
		t.Fatalf("252K/512K unexpectedly triggered handover: prompted=%d handover=%+v usage=%+v", prompted.Load(), sp.handover, sp.routerUsage)
	}
	if sp.routerUsage.Window != 512000 || sp.routerUsage.Pct() != 49 {
		t.Fatalf("252K/512K usage = %+v (pct=%d), want Window=512000 Pct=49", sp.routerUsage, sp.routerUsage.Pct())
	}

	// 273K used -> crosses 272K soft cap -> triggers handover cleanly with token hint!
	writeTestClaudeTranscriptUsage(t, srv.home, sp.routerDir(), sessID, 1000, 271000, 1000)
	slug := strings.NewReplacer("/", "-", "_", "-").Replace(sp.routerDir())
	trPath := filepath.Join(srv.home, ".claude", "projects", slug, sessID+".jsonl")
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(trPath, future, future)

	sp.checkHandoverAt(context.Background(), live, false, now.Add(5*time.Second))
	if prompted.Load() != 1 || sp.handover == nil {
		t.Fatalf("273K/512K failed to trigger 272K soft-cap handover: prompted=%d handover=%+v usage=%+v", prompted.Load(), sp.handover, sp.routerUsage)
	}
	promptMu.Lock()
	gotPrompt := lastPrompt
	promptMu.Unlock()
	if !strings.Contains(gotPrompt, "273K tokens") {
		t.Fatalf("handover prompt = %q, want 273K tokens", gotPrompt)
	}

	// Disable soft cap (-1): 330K stays below safeAutoCompactTokens(409600)=335872; 336K triggers before auto-compact!
	sp.mu.Lock()
	sp.handover = nil
	sp.st.Settings.RotateMaxTokens = -1
	sp.mu.Unlock()

	writeTestClaudeTranscriptUsage(t, srv.home, sp.routerDir(), sessID, 1000, 328000, 1000)
	future2 := future.Add(2 * time.Second)
	_ = os.Chtimes(trPath, future2, future2)
	sp.checkHandoverAt(context.Background(), live, false, now.Add(10*time.Second))
	if prompted.Load() != 1 || sp.handover != nil {
		t.Fatalf("330K/512K (soft cap off) unexpectedly triggered before safeAutoCompact 335872: prompted=%d handover=%+v", prompted.Load(), sp.handover)
	}

	writeTestClaudeTranscriptUsage(t, srv.home, sp.routerDir(), sessID, 1000, 334000, 1000)
	future3 := future2.Add(2 * time.Second)
	_ = os.Chtimes(trPath, future3, future3)
	sp.checkHandoverAt(context.Background(), live, false, now.Add(15*time.Second))
	if prompted.Load() != 2 || sp.handover == nil {
		t.Fatalf("336K/512K (soft cap off) failed to trigger safe auto-compact handover: prompted=%d handover=%+v", prompted.Load(), sp.handover)
	}
	promptMu.Lock()
	gotPrompt2 := lastPrompt
	promptMu.Unlock()
	if !strings.Contains(gotPrompt2, "336K tokens") {
		t.Fatalf("safe auto-compact handover prompt = %q, want 336K tokens", gotPrompt2)
	}
}

func TestRouterContextWindowCodexConfigTOML(t *testing.T) {
	origReadEnv := readProcessEnvFn
	t.Cleanup(func() { readProcessEnvFn = origReadEnv })
	readProcessEnvFn = func(pid int) (map[string]string, error) {
		return nil, os.ErrNotExist
	}

	// 1) Pure TOML parsing: top-level, underscores, inline comments, and [profiles.*] overrides.
	raw := `
# Global defaults
model_context_window = 500_000 # half million
model_auto_compact_token_limit = 400_000 # 80%
profile = "default_prof"

[profiles.default_prof]
model_auto_compact_token_limit = 360000

[profiles.small]
model_context_window = 200000
model_auto_compact_token_limit = 160000

[projects."/tmp/ignored"]
model_auto_compact_token_limit = 999999
`
	if got := parseCodexConfigContextWindow(raw, ""); got != (contextWindowSpec{ContextWindow: 500000, AutoCompactWindow: 360000}) {
		t.Fatalf("parseCodexConfigContextWindow(active profile) = %+v, want {500000 360000}", got)
	}
	if got := parseCodexConfigContextWindow(raw, "small"); got != (contextWindowSpec{ContextWindow: 200000, AutoCompactWindow: 160000}) {
		t.Fatalf("parseCodexConfigContextWindow(cli profile small) = %+v, want {200000 160000}", got)
	}
	if got := parseCodexConfigContextWindow("model_auto_compact_token_limit = 400000\n", ""); got != (contextWindowSpec{ContextWindow: 0, AutoCompactWindow: 400000}) {
		t.Fatalf("parseCodexConfigContextWindow(compact only) = %+v, want {0 400000}", got)
	}

	// 2) Server.codexWindowSpec reads $CODEX_HOME/config.toml and respects argv -c overrides.
	srv, sp := newHandoverTestSuper(t)
	srv.dataDir = sp.dir
	codexHome := filepath.Join(srv.home, ".codex")
	t.Setenv("CODEX_HOME", codexHome)
	if err := os.MkdirAll(codexHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte("model_context_window = 500000\nmodel_auto_compact_token_limit = 400000\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := srv.codexWindowSpec(nil); got != (contextWindowSpec{ContextWindow: 500000, AutoCompactWindow: 400000}) {
		t.Fatalf("codexWindowSpec(nil) = %+v, want {500000 400000}", got)
	}
	// argv -c model_auto_compact_token_limit overrides config.toml while keeping model_context_window.
	if got := srv.codexWindowSpec([]string{"-c", "model_auto_compact_token_limit=300000"}); got != (contextWindowSpec{ContextWindow: 500000, AutoCompactWindow: 300000}) {
		t.Fatalf("codexWindowSpec(-c compact=300k) = %+v, want {500000 300000}", got)
	}
	// argv -c model_context_window matching config.toml keeps config.toml compact limit.
	if got := srv.codexWindowSpec([]string{"-c", "model_context_window=500000"}); got != (contextWindowSpec{ContextWindow: 500000, AutoCompactWindow: 400000}) {
		t.Fatalf("codexWindowSpec(-c window=500k) = %+v, want {500000 400000}", got)
	}
	// argv -c model_context_window changing to 128K must NOT bleed stale 400K auto-compact.
	if got := srv.codexWindowSpec([]string{"-c", "model_context_window=128000"}); got != (contextWindowSpec{ContextWindow: 128000, AutoCompactWindow: 0}) {
		t.Fatalf("codexWindowSpec(-c window=128k) = %+v, want {128000 0}", got)
	}
	// argv -c compact BEFORE -c window keeps both.
	if got := extractProcessArgvContextWindow([]string{"codex", "-c", "model_auto_compact_token_limit=300_000", "-c", "model_context_window=500_000"}, "", srv.home); got != (contextWindowSpec{ContextWindow: 500000, AutoCompactWindow: 300000}) {
		t.Fatalf("extractProcessArgvContextWindow(compact then window) = %+v, want {500000 300000}", got)
	}

	// 3) Live Codex router without -c argv picks up config.toml auto_compact_token_limit=400000
	//    even when config.toml omits model_context_window and rollout JSONL reports 500000.
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte("model_auto_compact_token_limit = 400000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sid := "019a0000-0000-7000-8000-00000000c0de"
	sessDir := filepath.Join(codexHome, "sessions", "2026", "12", "22")
	if err := os.MkdirAll(sessDir, 0o700); err != nil {
		t.Fatal(err)
	}
	rolloutPath := filepath.Join(sessDir, "rollout-2026-12-22-"+sid+".jsonl")
	if err := os.WriteFile(rolloutPath, []byte(`{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"total_tokens":329000},"model_context_window":500000}}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var prompted atomic.Int32
	srv.herdr = startMockProcessInfoHerdr(t, func(method string, params map[string]any) (any, *HerdrError) {
		switch method {
		case "pane.process_info":
			return map[string]any{
				"process_info": map[string]any{
					"pane_id":                     params["pane_id"],
					"foreground_process_group_id": 3101,
					"foreground_processes": []any{
						map[string]any{
							"pid":  3101,
							"name": "codex",
							"argv": []string{"codex", "--dangerously-bypass-approvals-and-sandbox"},
							"cwd":  sp.routerDir(),
						},
					},
				},
			}, nil
		case "agent.prompt", "pane.send_input":
			prompted.Add(1)
		}
		return map[string]any{}, nil
	})

	sp.st.Settings.RouterKind = "codex"
	sp.st.Settings.RotatePct = 0        // default 75% (375K of 500K)
	sp.st.Settings.RotateMaxTokens = -1 // disable soft cap so safeAutoCompactTokens(400K)=328K is tested directly
	sp.setRouterLaunch(routerLaunchOf(sp.st.Settings))
	now := time.Now()
	sp.routerLaunchAt = now.Add(-10 * time.Minute)

	live := map[string]liveAgent{
		routerName: {Pane: "w20:p1", Kind: "codex", Status: "idle", Ready: true, Session: sid},
	}
	sp.checkHandoverAt(context.Background(), live, false, now)
	if sp.routerUsage.Window != 500000 || sp.routerUsage.AutoCompactWindow != 400000 {
		t.Fatalf("codex compact-only config.toml usage = %+v, want Window=500000 AutoCompactWindow=400000", sp.routerUsage)
	}
	if prompted.Load() != 1 || sp.handover == nil {
		t.Fatalf("codex 329K/500K (config.toml auto_compact=400K -> safe=328K) failed to trigger handover: prompted=%d handover=%+v", prompted.Load(), sp.handover)
	}

	// 3b) Live Codex process with -c model_auto_compact_token_limit=300000 overrides config.toml's 400000.
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte("model_context_window = 500000\nmodel_auto_compact_token_limit = 400000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv.herdr = startMockProcessInfoHerdr(t, func(method string, params map[string]any) (any, *HerdrError) {
		if method == "pane.process_info" {
			return map[string]any{
				"process_info": map[string]any{
					"pane_id":                     params["pane_id"],
					"foreground_process_group_id": 3102,
					"foreground_processes": []any{
						map[string]any{
							"pid":  3102,
							"name": "codex",
							"argv": []string{"codex", "-c", "model_auto_compact_token_limit=300000"},
							"cwd":  sp.routerDir(),
						},
					},
				},
			}, nil
		}
		return map[string]any{}, nil
	})
	sp.mu.Lock()
	sp.handover = nil
	sp.setRouterCanonicalLocked(nil)
	sp.routerWindowProbe = nil
	sp.mu.Unlock()
	if got := sp.resolveRouterWindow(context.Background(), liveAgent{Pane: "w20:p2", Kind: "codex", Status: "idle", Ready: true, Session: "sess-override"}, now); got != (contextWindowSpec{ContextWindow: 500000, AutoCompactWindow: 300000}) {
		t.Fatalf("codex live argv override = %+v, want {500000 300000}", got)
	}

	// 4) Standalone bridge plugin with detect_as="codex" must NOT bleed ~/.codex/config.toml.
	wrapper := filepath.Join(sp.dir, "codex-proxy-bin")
	if err := writeExecFile(wrapper, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeTestBridgePluginManifest(t, sp.dir, "bare-codex-proxy", map[string]any{
		"id":          "bare-codex-proxy",
		"name":        "Bare Codex Proxy",
		"description": "Standalone plugin with detect_as=codex",
		"kind":        "bridge",
		"version":     "1.0.0",
		"agent": map[string]any{
			"protocol":  "tui",
			"detect_as": "codex",
			"command":   wrapper,
		},
	})
	srv.herdr = startMockProcessInfoHerdr(t, func(method string, params map[string]any) (any, *HerdrError) {
		if method == "pane.process_info" {
			return map[string]any{
				"process_info": map[string]any{
					"pane_id":                     params["pane_id"],
					"foreground_process_group_id": 3103,
					"foreground_processes": []any{
						map[string]any{
							"pid":  3103,
							"name": "codex",
							"argv": []string{"codex"},
							"cwd":  sp.routerDir(),
						},
					},
				},
			}, nil
		}
		return map[string]any{}, nil
	})
	sp.mu.Lock()
	sp.handover = nil
	sp.setRouterCanonicalLocked(nil)
	sp.routerWindowProbe = nil
	sp.st.Settings.RouterKind = "bare-codex-proxy"
	sp.mu.Unlock()
	sp.setRouterLaunch(routerLaunchOf(sp.st.Settings))
	if got := sp.routerWindowLocked(); got != 200000 {
		t.Fatalf("bare-codex-proxy window = %d, want 200000 (must not bleed ~/.codex/config.toml)", got)
	}
	proxyWin := sp.resolveRouterWindow(context.Background(), liveAgent{Pane: "w21:p1", Kind: "codex", Status: "idle", Session: "other"}, now)
	if proxyWin.AutoCompactWindow != 0 || proxyWin.ContextWindow != 200000 {
		t.Fatalf("bare-codex-proxy resolveRouterWindow = %+v, want {200000 0} (must not bleed ~/.codex/config.toml)", proxyWin)
	}
}

func TestRouterContextWindowRestartAndHotSwapRecovery(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CLAUDE_CODE_MAX_CONTEXT_TOKENS", "")
	t.Setenv("CLAUDE_CODE_AUTO_COMPACT_WINDOW", "")
	t.Setenv("ANTHROPIC_MODEL", "")

	origReadEnv := readProcessEnvFn
	t.Cleanup(func() { readProcessEnvFn = origReadEnv })

	home := t.TempDir()
	calicoDir := filepath.Join(home, ".calico")
	if err := os.MkdirAll(calicoDir, 0o700); err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(calicoDir, "proxy-launch")
	if err := writeExecFile(wrapper, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeTestBridgePluginManifest(t, calicoDir, "proxy-claude", map[string]any{
		"id":          "proxy-claude",
		"name":        "Proxy Claude",
		"description": "TUI proxy without manifest window (relies on runtime env)",
		"kind":        "bridge",
		"version":     "0.1.0",
		"agent": map[string]any{
			"protocol":  "tui",
			"detect_as": "claude",
			"command":   wrapper,
		},
	})

	// Hub 1: opens SQLite store, has an already-running proxy router pane from pre-upgrade
	// (router_canonical initially has context_window=0).
	dbPath := filepath.Join(calicoDir, "herd.db")
	db1, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB hub1: %v", err)
	}
	st1, err := loadState(db1, home)
	if err != nil {
		t.Fatalf("loadState hub1: %v", err)
	}
	st1.Settings.RouterKind = "proxy-claude"
	st1.Settings.RouterModel = "team-plan:model-512k"
	srv1 := &Server{home: home, dataDir: calicoDir, token: "tok"}
	sp1 := &Super{s: srv1, db: db1, dir: calicoDir, st: st1, subs: map[chan struct{}]bool{}}
	srv1.sup = sp1
	sp1.setRouterLaunch(routerLaunchOf(st1.Settings))
	sp1.recordCanonicalRouterLaunchLocked("w9:p1", "claude", "sess-live-512k", time.Now())

	writeTestClaudeTranscriptUsage(t, home, sp1.routerDir(), "sess-live-512k", 2000, 75000, 863)

	readProcessEnvFn = func(pid int) (map[string]string, error) {
		if pid == 9001 {
			return map[string]string{
				"CLAUDE_CODE_MAX_CONTEXT_TOKENS":  "512000",
				"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "409600",
			}, nil
		}
		return nil, os.ErrNotExist
	}
	srv1.herdr = startMockProcessInfoHerdr(t, func(method string, params map[string]any) (any, *HerdrError) {
		if method == "pane.process_info" {
			return map[string]any{
				"process_info": map[string]any{
					"pane_id":                     params["pane_id"],
					"foreground_process_group_id": 9001,
					"foreground_processes": []any{
						map[string]any{
							"pid":  9001,
							"name": "claude",
							"argv": []string{"/usr/local/bin/claude", "--model", "team-plan:model-512k"},
							"cwd":  sp1.routerDir(),
						},
					},
				},
			}, nil
		}
		return map[string]any{}, nil
	})

	live := map[string]liveAgent{
		routerName: {Pane: "w9:p1", Kind: "claude", Status: "done", Session: "sess-live-512k"},
	}
	sp1.checkHandoverAt(context.Background(), live, false, time.Now())
	if sp1.routerUsage.Window != 512000 || sp1.routerUsage.Pct() != 15 {
		t.Fatalf("Hub 1 checkHandoverAt usage = %+v (pct=%d), want Window=512000 Pct=15", sp1.routerUsage, sp1.routerUsage.Pct())
	}
	if err := saveState(db1, st1, nil); err != nil {
		t.Fatalf("saveState hub1: %v", err)
	}
	_ = db1.Close()

	// Hub 2: simulated restart/hot-swap reading the same SQLite DB.
	// Even if /proc env is unreadable and pane.process_info is never called (or fails),
	// persisted router_canonical restores 512000/409600 immediately.
	readProcessEnvFn = func(pid int) (map[string]string, error) { return nil, os.ErrPermission }
	var hub2ProcInfoCalls atomic.Int32
	db2, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB hub2: %v", err)
	}
	defer db2.Close()
	st2, err := loadState(db2, home)
	if err != nil {
		t.Fatalf("loadState hub2: %v", err)
	}
	srv2 := &Server{home: home, dataDir: calicoDir, token: "tok"}
	srv2.herdr = startMockProcessInfoHerdr(t, func(method string, params map[string]any) (any, *HerdrError) {
		if method == "pane.process_info" {
			hub2ProcInfoCalls.Add(1)
			return nil, &HerdrError{Code: "unavailable", Message: "should not be needed"}
		}
		return map[string]any{}, nil
	})
	sp2 := &Super{s: srv2, db: db2, dir: calicoDir, st: st2, subs: map[chan struct{}]bool{}}
	srv2.sup = sp2

	// Before even the first checkHandoverAt tick, /api/super already restores context_window=512000.
	coldView := srv2.superStateWithLive(live)
	if coldView.Router.ContextWindow != 512000 {
		t.Fatalf("Hub 2 cold-start superStateWithLive ContextWindow = %d, want 512000", coldView.Router.ContextWindow)
	}

	// First checkHandoverAt on Hub 2 restores 512000/409600 from SQLite with zero ProcessInfo calls.
	sp2.checkHandoverAt(context.Background(), live, false, time.Now())
	if hub2ProcInfoCalls.Load() != 0 {
		t.Fatalf("Hub 2 should restore window from router_canonical without calling ProcessInfo, calls=%d", hub2ProcInfoCalls.Load())
	}
	if sp2.routerUsage.Used != 77863 || sp2.routerUsage.Window != 512000 || sp2.routerUsage.AutoCompactWindow != 409600 || sp2.routerUsage.Pct() != 15 {
		t.Fatalf("Hub 2 restored usage = %+v (pct=%d), want Used=77863 Window=512000 AutoCompact=409600 Pct=15", sp2.routerUsage, sp2.routerUsage.Pct())
	}

	// Pending config change (user picks native claude without restarting w9:p1) keeps 512000 bound to w9:p1.
	sp2.mu.Lock()
	sp2.st.Settings.RouterKind = "claude"
	sp2.st.Settings.RouterModel = ""
	sp2.mu.Unlock()
	pendingView := srv2.superStateWithLive(live)
	if !pendingView.Router.Pending || pendingView.Router.ContextWindow != 512000 {
		t.Fatalf("pending switch should keep running session window=512000, got %+v", pendingView.Router)
	}

	// Launching a brand-new native claude session on pane w10:p1 clears the old proxy window cleanly.
	sp2.mu.Lock()
	sp2.setRouterLaunch(routerLaunchOf(sp2.st.Settings))
	sp2.recordCanonicalRouterLaunchWithWindowLocked("w10:p1", "claude", "sess-native-200k", contextWindowSpec{}, time.Time{}, time.Now())
	sp2.mu.Unlock()
	writeTestClaudeTranscriptUsage(t, home, sp2.routerDir(), "sess-native-200k", 2000, 38000, 0)
	liveNew := map[string]liveAgent{
		routerName: {Pane: "w10:p1", Kind: "claude", Status: "done", Session: "sess-native-200k"},
	}
	sp2.checkHandoverAt(context.Background(), liveNew, false, time.Now())
	if sp2.routerUsage.Window != 200000 || sp2.routerUsage.Pct() != 20 {
		t.Fatalf("new native claude session leaked old proxy window: %+v (pct=%d), want Window=200000 Pct=20", sp2.routerUsage, sp2.routerUsage.Pct())
	}
}
