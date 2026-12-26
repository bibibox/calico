package calico

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func writeTestBridgeTUIPlugin(t *testing.T, calicoDir, id, binPath, detectAs string) {
	t.Helper()
	plugDir := filepath.Join(calicoDir, "plugins", id)
	if err := os.MkdirAll(plugDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := map[string]any{
		"schema_version": 2,
		"id":             id,
		"name":           "Custom Wrapper " + id,
		"description":    "Generic TUI wrapper plugin for router pending tests",
		"kind":           "bridge",
		"version":        "1.0.0",
		"agent": map[string]any{
			"id":        id,
			"protocol":  "tui",
			"command":   binPath,
			"detect_as": detectAs,
			"efforts":   []string{"low", "medium", "high"},
		},
	}
	b, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plugDir, "plugin.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeTestLegacyAgentPlugin(t *testing.T, calicoDir, id, protocol, binPath, detectAs string) {
	t.Helper()
	agentsDir := filepath.Join(calicoDir, "agents")
	if err := os.MkdirAll(agentsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	spec := map[string]any{
		"id":       id,
		"protocol": protocol,
		"command":  binPath,
	}
	if detectAs != "" {
		spec["detect_as"] = detectAs
	}
	b, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentsDir, id+".json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRouterPendingCustomTUIPluginDetectAs(t *testing.T) {
	t.Parallel()
	dbDir := t.TempDir()
	binDir := filepath.Join(dbDir, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	wrapperBin := writeExecutable(t, binDir, "custom-claude-tui", "#!/bin/sh\nexit 0\n")
	writeTestBridgeTUIPlugin(t, dbDir, "custom-claude-tui", wrapperBin, "claude")

	db, err := openDB(filepath.Join(dbDir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := defaultState(dbDir)
	st.Settings.RouterKind = "custom-claude-tui"
	st.Settings.RouterModel = "sonnet"
	st.Settings.RouterEffort = "medium"
	st.Settings.RouterArgs = []string{"--verbose"}
	st.Settings.AskPermissions = false

	sup := &Super{db: db, st: st, dir: dbDir, subs: map[chan struct{}]bool{}}
	sup.setRouterRun([2]string{"sonnet", "medium"})
	sup.setRouterLaunch(routerLaunchOf(st.Settings))

	srv := &Server{
		token:   "tok",
		home:    dbDir,
		dataDir: dbDir,
		sup:     sup,
		herdr:   newHerdr(filepath.Join(dbDir, "missing.sock"), "hub", dbDir),
		web:     fstest.MapFS{"index.html": {Data: []byte("ok")}, "app.js": {Data: []byte("")}, "app.css": {Data: []byte("")}},
	}
	sup.s = srv
	handler := srv.Routes()

	save := func(s Settings) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"settings": s})
		req := httptest.NewRequest(http.MethodPost, "/api/super/settings", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /api/super/settings -> %d: %s", rec.Code, rec.Body.String())
		}
	}

	pendingFor := func(liveKind string) bool {
		t.Helper()
		sup.mu.Lock()
		defer sup.mu.Unlock()
		return sup.routerPendingLocked(liveKind, sup.st.Settings)
	}

	orig := st.Settings

	// 1. Matching launch config + Herdr reporting the plugin's detect_as native kind ("claude") -> pending=false.
	if pendingFor("claude") {
		t.Fatal("expected pending=false when TUI plugin config matches and live pane detects as detect_as=claude")
	}
	liveClaude := map[string]liveAgent{
		routerName: {Pane: "%1", Kind: "claude", Status: "idle"},
	}
	view := srv.superStateWithLive(liveClaude)
	if !view.Router.Alive || view.Router.Pending {
		t.Fatalf("superStateWithLive should report Alive=true Pending=false for matching detect_as pane, got %+v", view.Router)
	}

	// 2. Real config changes must still surface pending=true even while live kind matches detect_as.
	cases := []struct {
		name   string
		mutate func(*Settings)
	}{
		{"model", func(s *Settings) { s.RouterModel = "opus" }},
		{"effort", func(s *Settings) { s.RouterEffort = "high" }},
		{"args", func(s *Settings) { s.RouterArgs = []string{"--verbose", "--debug"} }},
		{"ask_permissions", func(s *Settings) { s.AskPermissions = true }},
		{"switch_to_native_kind", func(s *Settings) { s.RouterKind = "claude" }},
	}
	for _, tc := range cases {
		next := orig
		next.RouterArgs = append([]string(nil), orig.RouterArgs...)
		tc.mutate(&next)
		save(next)
		if !pendingFor("claude") {
			t.Fatalf("%s: expected pending=true when live kind is claude", tc.name)
		}
		if v := srv.superStateWithLive(liveClaude); !v.Router.Pending {
			t.Fatalf("%s: expected superStateWithLive Router.Pending=true", tc.name)
		}
		save(orig)
		if pendingFor("claude") {
			t.Fatalf("%s: expected pending=false after reverting settings", tc.name)
		}
	}

	// 3. Mismatched live detected kind must still return pending=true even when router_launch matches.
	for _, wrongKind := range []string{"codex", "agy", "other-tui-plugin"} {
		if !pendingFor(wrongKind) {
			t.Fatalf("expected pending=true when live detected kind is %q (plugin declares detect_as=claude)", wrongKind)
		}
	}
	liveCodex := map[string]liveAgent{
		routerName: {Pane: "%1", Kind: "codex", Status: "idle"},
	}
	if v := srv.superStateWithLive(liveCodex); !v.Router.Pending {
		t.Fatalf("superStateWithLive must report Pending=true on mismatched live kind codex, got %+v", v.Router)
	}

	// 4. Switching from native claude to custom-claude-tui (same detect_as="claude") must still be pending=true.
	native := orig
	native.RouterKind = "claude"
	sup.mu.Lock()
	sup.setRouterLaunch(routerLaunchOf(native))
	sup.mu.Unlock()
	if !pendingFor("claude") {
		t.Fatal("expected pending=true when launched as native claude and configured for custom-claude-tui")
	}
}

func TestRouterPendingDetectAsEdgeCases(t *testing.T) {
	t.Parallel()
	dbDir := t.TempDir()
	binDir := filepath.Join(dbDir, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	wrapperBin := writeExecutable(t, binDir, "generic-tui-cli", "#!/bin/sh\nexit 0\n")

	// Legacy agents/*.json TUI plugin with alias detect_as ("antigravity" -> "agy").
	writeTestLegacyAgentPlugin(t, dbDir, "custom-agy-tui", "tui", wrapperBin, "antigravity")
	// TUI plugin without detect_as (defaults to plugin ID).
	writeTestLegacyAgentPlugin(t, dbDir, "custom-plain-tui", "tui", wrapperBin, "")
	// TUI plugin opting out of HERDR_AGENT via detect_as="none".
	writeTestLegacyAgentPlugin(t, dbDir, "custom-none-tui", "tui", wrapperBin, "none")
	// ACP plugin declaring detect_as (must be ignored since ACP reports its own plugin ID).
	writeTestLegacyAgentPlugin(t, dbDir, "custom-acp-plugin", "acp", wrapperBin, "claude")
	// Bridge plugin declaring detect_as="claude" for legacy router_run baseline test.
	writeTestBridgeTUIPlugin(t, dbDir, "custom-claude-tui", wrapperBin, "claude")

	db, err := openDB(filepath.Join(dbDir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	st := defaultState(dbDir)
	sup := &Super{db: db, st: st, dir: dbDir, subs: map[chan struct{}]bool{}}
	srv := &Server{
		token:   "tok",
		home:    dbDir,
		dataDir: dbDir,
		sup:     sup,
		herdr:   newHerdr(filepath.Join(dbDir, "missing.sock"), "hub", dbDir),
	}
	sup.s = srv

	check := func(kind, live string, wantPending bool) {
		t.Helper()
		s := defaultState(dbDir).Settings
		s.RouterKind = kind
		s.RouterModel = "default-model"
		sup.mu.Lock()
		sup.setRouterLaunch(routerLaunchOf(s))
		got := sup.routerPendingLocked(live, s)
		sup.mu.Unlock()
		if got != wantPending {
			t.Fatalf("kind=%q live=%q: routerPendingLocked = %v, want %v", kind, live, got, wantPending)
		}
	}

	// Alias normalization for detect_as="antigravity" -> "agy".
	check("custom-agy-tui", "agy", false)
	check("custom-agy-tui", "antigravity", false)
	check("custom-agy-tui", "claude", true)

	// No detect_as declared -> only exact plugin ID passes.
	check("custom-plain-tui", "custom-plain-tui", false)
	check("custom-plain-tui", "claude", true)

	// detect_as="none" -> does not accept unrelated native kinds.
	check("custom-none-tui", "custom-none-tui", false)
	check("custom-none-tui", "", false)
	check("custom-none-tui", "claude", true)

	// ACP plugin -> ignores detect_as, only exact plugin ID passes.
	check("custom-acp-plugin", "custom-acp-plugin", false)
	check("custom-acp-plugin", "claude", true)

	// Legacy pre-upgrade baseline (only router_run, no router_launch) still respects detect_as and model changes.
	legacyDB, err := openDB(filepath.Join(t.TempDir(), "legacy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer legacyDB.Close()
	legacySup := &Super{db: legacyDB, st: defaultState(dbDir), dir: dbDir, subs: map[chan struct{}]bool{}}
	legacySup.s = &Server{home: dbDir, dataDir: dbDir, sup: legacySup}
	legacySup.setRouterRun([2]string{"sonnet", "medium"})

	s := legacySup.st.Settings
	s.RouterKind = "custom-claude-tui"
	s.RouterModel = "sonnet"
	s.RouterEffort = "medium"

	legacySup.mu.Lock()
	if legacySup.routerPendingLocked("claude", s) {
		legacySup.mu.Unlock()
		t.Fatal("legacy router_run baseline: expected pending=false when model/effort match and live=claude")
	}
	if !legacySup.routerPendingLocked("codex", s) {
		legacySup.mu.Unlock()
		t.Fatal("legacy router_run baseline: expected pending=true when live=codex mismatches detect_as=claude")
	}
	sChanged := s
	sChanged.RouterModel = "opus"
	if !legacySup.routerPendingLocked("claude", sChanged) {
		legacySup.mu.Unlock()
		t.Fatal("legacy router_run baseline: expected pending=true when model changed")
	}
	legacySup.mu.Unlock()
}
