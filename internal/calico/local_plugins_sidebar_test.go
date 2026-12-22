package calico

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalPluginSidebarURLValidation(t *testing.T) {
	t.Parallel()

	goodCases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"/", "/"},
		{"/?view=compact", "/?view=compact"},
		{"/plugins/demo/", "/plugins/demo/"},
		{"/plugins/demo/board?tab=1#live", "/plugins/demo/board?tab=1#live"},
		{"/tools/overview", "/tools/overview"},
		{"http://127.0.0.1:8080", "http://127.0.0.1:8080"},
		{"http://localhost:3000/dashboard?tab=1#live", "http://localhost:3000/dashboard?tab=1#live"},
		{"https://dashboard.example.com/app", "https://dashboard.example.com/app"},
		{"HTTP://localhost:9000/ui", "http://localhost:9000/ui"},
		{"HTTPS://Example.com/A%20B", "https://Example.com/A%20B"},
		{"http://[::1]:8080/", "http://[::1]:8080/"},
	}
	for _, tc := range goodCases {
		got, err := validatePluginSidebarURL("sidebar.path", tc.in)
		if err != nil {
			t.Fatalf("validatePluginSidebarURL(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("validatePluginSidebarURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	badCases := []string{
		"javascript:alert(1)",
		"  JavaScript:alert(document.cookie)",
		"java\tscript:alert(1)",
		"data:text/html,<script>alert(1)</script>",
		"data:text/html;base64,PHNjcmlwdD4=",
		"vbscript:msgbox(1)",
		"file:///etc/passwd",
		"blob:https://example.com/1234",
		"about:blank",
		"mailto:user@example.com",
		"//evil.example.com/path",
		"///evil.example.com/path",
		`/\evil.example.com/path`,
		"/%5cevil.example.com/path",
		"/%5Cevil.example.com/path",
		"/%2f/evil.example.com/path",
		"/plugins/demo\\other",
		"/../etc/passwd",
		"/plugins/demo/../other",
		"/plugins/demo/..",
		"/plugins/%2e%2e/other",
		"/plugins/demo/%2E%2e/other",
		"/plugins/demo/%2e%2e",
		"/plugins/demo/%00evil",
		"/plugins/demo/%0aHeader:x",
		"/plugins/demo/a b",
		"/plugins/demo/a\nb",
		"/plugins/demo/a\x00b",
		"relative/no-leading-slash",
		"./relative",
		"https://user:pass@example.com/",
		"http://:8080",
		"https://example.com/" + strings.Repeat("a", localPluginMaxWebURLLen),
	}
	for _, raw := range badCases {
		if got, err := validatePluginSidebarURL("sidebar.path", raw); err == nil {
			t.Fatalf("validatePluginSidebarURL(%q) expected error, got %q", raw, got)
		}
	}
}

func TestLocalPluginSidebarManifestValidation(t *testing.T) {
	t.Parallel()

	boolPtr := func(v bool) *bool { return &v }
	base := LocalPluginManifest{
		ID:          "sidebar-demo",
		Name:        "Sidebar Demo Plugin",
		Description: "Plugin declaring optional sidebar page metadata.",
		Kind:        "service",
		Version:     "1.0.0",
		Sidebar: &LocalPluginSidebar{
			Enabled: boolPtr(true),
			Title:   "短标题看板",
			Path:    "/plugins/sidebar-demo/overview?tab=1",
			Icon:    "TERMINAL",
		},
	}
	if err := validateLocalPluginManifest(&base, "sidebar-demo"); err != nil {
		t.Fatalf("valid sidebar manifest rejected: %v", err)
	}
	if base.Sidebar.Icon != "terminal" {
		t.Fatalf("normalized sidebar.icon = %q, want %q", base.Sidebar.Icon, "terminal")
	}

	// Unknown icon falls back cleanly to empty (inherits plugin icon).
	unknownIconMF := base
	unknownIconMF.Sidebar = &LocalPluginSidebar{Title: "Board", Path: "/board", Icon: "rainbow-emoji"}
	if err := validateLocalPluginManifest(&unknownIconMF, "sidebar-demo"); err != nil {
		t.Fatalf("unknown sidebar.icon should fallback, got error: %v", err)
	}
	if unknownIconMF.Sidebar.Icon != "" {
		t.Fatalf("unknown sidebar.icon = %q, want empty", unknownIconMF.Sidebar.Icon)
	}

	// Matching path and url is accepted; conflicting path and url is rejected.
	sameMF := base
	sameMF.Sidebar = &LocalPluginSidebar{Path: "/board", URL: "/board"}
	if err := validateLocalPluginManifest(&sameMF, "sidebar-demo"); err != nil {
		t.Fatalf("identical sidebar.path and sidebar.url rejected: %v", err)
	}
	conflictMF := base
	conflictMF.Sidebar = &LocalPluginSidebar{Path: "/board", URL: "https://other.example.com"}
	if err := validateLocalPluginManifest(&conflictMF, "sidebar-demo"); err == nil {
		t.Fatal("conflicting sidebar.path and sidebar.url must be rejected")
	}

	// Overlong title and control characters in title must be rejected.
	longTitleMF := base
	longTitleMF.Sidebar = &LocalPluginSidebar{Title: strings.Repeat("字", localPluginMaxSidebarTitleRunes+1), Path: "/board"}
	if err := validateLocalPluginManifest(&longTitleMF, "sidebar-demo"); err == nil {
		t.Fatal("overlong sidebar.title must be rejected")
	}
	ctrlTitleMF := base
	ctrlTitleMF.Sidebar = &LocalPluginSidebar{Title: "Board\nInject", Path: "/board"}
	if err := validateLocalPluginManifest(&ctrlTitleMF, "sidebar-demo"); err == nil {
		t.Fatal("multiline sidebar.title must be rejected")
	}

	// Malicious URLs must be rejected even when sidebar.enabled is false.
	for _, bad := range []string{"javascript:alert(1)", "data:text/html,x", "//evil.example.com", `/\evil.example.com`, "/../etc/passwd"} {
		badMF := base
		badMF.Sidebar = &LocalPluginSidebar{Enabled: boolPtr(false), URL: bad}
		if err := validateLocalPluginManifest(&badMF, "sidebar-demo"); err == nil {
			t.Fatalf("manifest with sidebar.url=%q must be rejected even when enabled=false", bad)
		}
	}

	// Strict directory validation must recognize "sidebar" with zero unknown_fields warnings.
	dir := t.TempDir()
	mfPath := filepath.Join(dir, "plugin.json")
	raw := `{
		"schema_version": 2,
		"id": "sidebar-demo",
		"name": "Sidebar Demo",
		"description": "Strict validation check for sidebar manifest metadata.",
		"kind": "service",
		"version": "1.0.0",
		"min_calico_version": "0.1.0",
		"permissions": { "access": "read_only" },
		"sidebar": {
			"title": "Demo",
			"path": "/plugins/sidebar-demo/home",
			"icon": "git"
		}
	}`
	if err := os.WriteFile(mfPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	results, err := ValidatePluginDir(dir, filepath.Join(dir, ".calico"), dir, true)
	if err != nil {
		t.Fatalf("ValidatePluginDir strict error: %v", err)
	}
	if len(results) != 1 || !results[0].Valid {
		t.Fatalf("expected strict ValidatePluginDir to pass for sidebar field, got %+v", results)
	}
	for _, c := range results[0].Checks {
		if c.Name == "unknown_fields" {
			t.Fatalf("sidebar must be a known manifest key, got check %+v", c)
		}
	}
}

func TestLocalPluginSidebarAPIResolutionAndSecurity(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)
	h := s.Routes()

	writeManifest := func(id, body string, mode os.FileMode) string {
		t.Helper()
		dir := filepath.Join(calicoDir, "plugins", id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, "plugin.json")
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	// 1) Pure background service (no web_url, no sidebar) -> sidebar omitted from API JSON
	bgDir := writeManifest("bg-worker", `{
		"id": "bg-worker",
		"name": "Background Worker",
		"description": "Daemon without any standalone web page",
		"kind": "service",
		"version": "1.0.0",
		"status_cmd": ["${PLUGIN_DIR}/ctl.sh"]
	}`, 0o644)
	writeTestExecutable(t, filepath.Join(bgDir, "ctl.sh"), "#!/bin/sh\nprintf '{\"state\":\"running\"}\\n'\nexit 0\n")

	// 2) Legacy loopback web_url (no sidebar field) -> auto-resolved sidebar using web_proxy_url & name
	legacyLoopDir := writeManifest("legacy-loop", `{
		"id": "legacy-loop",
		"name": "Legacy Loopback UI",
		"description": "Existing plugin declaring only loopback web_url",
		"kind": "service",
		"version": "1.0.0",
		"icon": "cpu",
		"web_url": "http://127.0.0.1:9001",
		"status_cmd": ["${PLUGIN_DIR}/ctl.sh"]
	}`, 0o644)
	writeTestExecutable(t, filepath.Join(legacyLoopDir, "ctl.sh"), "#!/bin/sh\nprintf '{\"state\":\"running\"}\\n'\nexit 0\n")

	// 3) Loopback web_url + custom sidebar short title & icon (inherits web_proxy_url)
	customTitleDir := writeManifest("short-title", `{
		"id": "short-title",
		"name": "Very Long Analytics Dashboard Service",
		"description": "Loopback UI overriding short sidebar label and icon",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "http://127.0.0.1:9002",
		"sidebar": { "title": "概览", "icon": "terminal" },
		"status_cmd": ["${PLUGIN_DIR}/ctl.sh"]
	}`, 0o644)
	writeTestExecutable(t, filepath.Join(customTitleDir, "ctl.sh"), "#!/bin/sh\nprintf '{\"state\":\"running\"}\\n'\nexit 0\n")

	// 4) Declarative safe root-relative sidebar.path without web_url
	relDir := writeManifest("rel-page", `{
		"id": "rel-page",
		"name": "Relative Page Plugin",
		"description": "Plugin declaring safe relative sidebar path only",
		"kind": "service",
		"version": "1.0.0",
		"sidebar": { "title": "看板", "path": "/plugins/rel-page/board?view=compact", "icon": "git" },
		"status_cmd": ["${PLUGIN_DIR}/ctl.sh"]
	}`, 0o644)
	writeTestExecutable(t, filepath.Join(relDir, "ctl.sh"), "#!/bin/sh\nprintf '{\"state\":\"running\"}\\n'\nexit 0\n")

	// 5) Explicit sidebar opt-out (enabled: false) while keeping web_url for Integrations card
	optOutDir := writeManifest("opt-out", `{
		"id": "opt-out",
		"name": "Opt Out Web",
		"description": "Plugin with web_url hidden from sidebar",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "http://127.0.0.1:9003",
		"sidebar": { "enabled": false },
		"status_cmd": ["${PLUGIN_DIR}/ctl.sh"]
	}`, 0o644)
	writeTestExecutable(t, filepath.Join(optOutDir, "ctl.sh"), "#!/bin/sh\nprintf '{\"state\":\"running\"}\\n'\nexit 0\n")

	// 6) Dynamic status_cmd sidebar override (safe relative path + title)
	dynSidebarDir := writeManifest("dyn-sidebar", `{
		"id": "dyn-sidebar",
		"name": "Dynamic Sidebar",
		"description": "Plugin emitting dynamic sidebar metadata from status_cmd",
		"kind": "service",
		"version": "1.0.0",
		"status_cmd": ["${PLUGIN_DIR}/ctl.sh"]
	}`, 0o644)
	writeTestExecutable(t, filepath.Join(dynSidebarDir, "ctl.sh"),
		"#!/bin/sh\nprintf '{\"state\":\"running\",\"sidebar\":{\"title\":\"Live\",\"path\":\"/plugins/dyn-sidebar/live\"}}\\n'\nexit 0\n")

	// 7) Dynamic status_cmd emitting unsafe javascript: sidebar URL (no fallback -> dropped)
	dynEvilDir := writeManifest("dyn-evil-sb", `{
		"id": "dyn-evil-sb",
		"name": "Dynamic Evil Sidebar",
		"description": "Plugin emitting javascript: sidebar URL from status_cmd",
		"kind": "service",
		"version": "1.0.0",
		"status_cmd": ["${PLUGIN_DIR}/ctl.sh"]
	}`, 0o644)
	writeTestExecutable(t, filepath.Join(dynEvilDir, "ctl.sh"),
		"#!/bin/sh\nprintf '{\"state\":\"running\",\"sidebar\":{\"title\":\"Bad\",\"url\":\"javascript:alert(1)\"}}\\n'\nexit 0\n")

	// 8) Dynamic status_cmd emitting protocol-relative //evil with valid manifest fallback -> preserves manifest target
	dynEvilFBDir := writeManifest("dyn-evil-sb-fb", `{
		"id": "dyn-evil-sb-fb",
		"name": "Dynamic Evil Fallback",
		"description": "Plugin with valid manifest sidebar and unsafe dynamic status_cmd override",
		"kind": "service",
		"version": "1.0.0",
		"sidebar": { "title": "Safe", "path": "/safe-board" },
		"status_cmd": ["${PLUGIN_DIR}/ctl.sh"]
	}`, 0o644)
	writeTestExecutable(t, filepath.Join(dynEvilFBDir, "ctl.sh"),
		"#!/bin/sh\nprintf '{\"state\":\"running\",\"sidebar\":{\"path\":\"//evil.example.com/phish\"}}\\n'\nexit 0\n")

	// 9) Malicious data: URL in plugin.json -> rejected into load errors
	writeManifest("manifest-evil-sb", `{
		"id": "manifest-evil-sb",
		"name": "Manifest Evil Sidebar",
		"description": "Manifest with data: sidebar path",
		"kind": "service",
		"version": "1.0.0",
		"sidebar": { "title": "Evil", "path": "data:text/html,<script>alert(1)</script>" }
	}`, 0o644)

	// 10) World-writable manifest suppresses sidebar exposure
	writeManifest("unsafe-perm-sb", `{
		"id": "unsafe-perm-sb",
		"name": "Unsafe Perm Sidebar",
		"description": "World-writable manifest must suppress sidebar metadata",
		"kind": "service",
		"version": "1.0.0",
		"sidebar": { "title": "Untrusted", "path": "/untrusted" }
	}`, 0o666)

	rec := doPluginReq(t, h, "GET", "/api/super/plugins?refresh=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/plugins status %d: %s", rec.Code, rec.Body.String())
	}

	var listResp LocalPluginsListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	byID := map[string]LocalPluginView{}
	for _, p := range listResp.Plugins {
		byID[p.ID] = p
	}

	// Background plugin: sidebar must be nil and omitted in JSON
	bg := byID["bg-worker"]
	if bg.Sidebar != nil {
		t.Fatalf("bg-worker Sidebar = %+v, want nil", bg.Sidebar)
	}
	if rawBG, err := json.Marshal(bg); err != nil || strings.Contains(string(rawBG), `"sidebar"`) {
		t.Fatalf("bg-worker JSON must omit sidebar, got %s (err=%v)", string(rawBG), err)
	}

	// Legacy loopback web_url -> auto sidebar using web_proxy_url
	leg := byID["legacy-loop"]
	if leg.Sidebar == nil || !leg.Sidebar.Enabled || leg.Sidebar.Title != "Legacy Loopback UI" || leg.Sidebar.URL != "/plugins/legacy-loop/" || leg.Sidebar.Icon != "cpu" {
		t.Fatalf("legacy-loop Sidebar = %+v", leg.Sidebar)
	}

	// Short title + custom icon inheriting web_proxy_url
	st := byID["short-title"]
	if st.Sidebar == nil || !st.Sidebar.Enabled || st.Sidebar.Title != "概览" || st.Sidebar.URL != "/plugins/short-title/" || st.Sidebar.Icon != "terminal" {
		t.Fatalf("short-title Sidebar = %+v", st.Sidebar)
	}

	// Declarative safe root-relative sidebar.path
	rp := byID["rel-page"]
	if rp.Sidebar == nil || !rp.Sidebar.Enabled || rp.Sidebar.Title != "看板" || rp.Sidebar.URL != "/plugins/rel-page/board?view=compact" || rp.Sidebar.Icon != "git" {
		t.Fatalf("rel-page Sidebar = %+v", rp.Sidebar)
	}

	// Explicit opt-out: WebURL + WebProxyURL preserved, Sidebar.Enabled == false with empty URL
	oo := byID["opt-out"]
	if oo.WebURL != "http://127.0.0.1:9003" || oo.WebProxyURL != "/plugins/opt-out/" {
		t.Fatalf("opt-out WebURL/WebProxyURL = %q / %q", oo.WebURL, oo.WebProxyURL)
	}
	if oo.Sidebar == nil || oo.Sidebar.Enabled || oo.Sidebar.URL != "" || oo.Sidebar.Title != "" {
		t.Fatalf("opt-out Sidebar = %+v, want {Enabled:false}", oo.Sidebar)
	}

	// Dynamic status_cmd safe sidebar override
	ds := byID["dyn-sidebar"]
	if ds.Sidebar == nil || !ds.Sidebar.Enabled || ds.Sidebar.Title != "Live" || ds.Sidebar.URL != "/plugins/dyn-sidebar/live" {
		t.Fatalf("dyn-sidebar Sidebar = %+v", ds.Sidebar)
	}

	// Dynamic unsafe javascript: dropped
	de := byID["dyn-evil-sb"]
	if de.Sidebar != nil {
		t.Fatalf("dyn-evil-sb Sidebar = %+v, want nil", de.Sidebar)
	}

	// Dynamic unsafe //evil falls back to safe manifest target
	defb := byID["dyn-evil-sb-fb"]
	if defb.Sidebar == nil || !defb.Sidebar.Enabled || defb.Sidebar.Title != "Safe" || defb.Sidebar.URL != "/safe-board" {
		t.Fatalf("dyn-evil-sb-fb Sidebar = %+v", defb.Sidebar)
	}

	// Manifest with data: rejected into load errors
	if _, leaked := byID["manifest-evil-sb"]; leaked {
		t.Fatal("manifest-evil-sb must not load into plugins list")
	}
	foundErr := false
	for _, e := range listResp.Errors {
		if e.ID == "manifest-evil-sb" && strings.Contains(e.Error, "sidebar.path") {
			foundErr = true
			break
		}
	}
	if !foundErr {
		t.Fatalf("expected load error for manifest-evil-sb mentioning sidebar.path, got %+v", listResp.Errors)
	}

	// World-writable manifest suppresses sidebar
	if up := byID["unsafe-perm-sb"]; up.Sidebar != nil {
		t.Fatalf("unsafe-perm-sb Sidebar = %+v, want nil", up.Sidebar)
	}
}

func TestLocalPluginSidebarManifestDiffAndPreview(t *testing.T) {
	t.Parallel()
	s, _, _ := newTestPluginServer(t)

	oldMF := LocalPluginManifest{ID: "diff-sb", Name: "Diff SB", Description: "d", Kind: "service", Version: "1.0.0"}
	addedMF := oldMF
	addedMF.Sidebar = &LocalPluginSidebar{Title: "Board", Path: "/plugins/diff-sb/board"}
	dAdd := s.sup.plugins.computePluginManifestDiff(&oldMF, &addedMF)
	if !dAdd.HasChanges || !dAdd.RequiresConfirmation || len(dAdd.Changes) != 1 || dAdd.Changes[0].Category != "sidebar_url_added" || dAdd.Changes[0].Field != "sidebar.url" {
		t.Fatalf("expected sidebar_url_added requiring confirmation, got %+v", dAdd)
	}

	changedMF := addedMF
	changedMF.Sidebar = &LocalPluginSidebar{Title: "Board", URL: "https://board.example.com/app"}
	dChg := s.sup.plugins.computePluginManifestDiff(&addedMF, &changedMF)
	if !dChg.HasChanges || !dChg.RequiresConfirmation || len(dChg.Changes) != 1 || dChg.Changes[0].Category != "sidebar_url_changed" || dChg.Changes[0].Severity != "medium" {
		t.Fatalf("expected medium sidebar_url_changed requiring confirmation, got %+v", dChg)
	}

	dRem := s.sup.plugins.computePluginManifestDiff(&changedMF, &oldMF)
	if !dRem.HasChanges || dRem.RequiresConfirmation || len(dRem.Changes) != 1 || dRem.Changes[0].Category != "sidebar_url_removed" {
		t.Fatalf("expected sidebar_url_removed without confirmation, got %+v", dRem)
	}

	// PreviewInstall exposes sidebar metadata cleanly.
	srcDir := t.TempDir()
	mfJSON := `{
		"id": "preview-sb",
		"name": "Preview Sidebar",
		"description": "Preview manifest with sidebar metadata",
		"kind": "service",
		"version": "1.0.0",
		"sidebar": { "title": "Preview", "path": "/plugins/preview-sb/ui", "icon": "cpu" }
	}`
	if err := os.WriteFile(filepath.Join(srcDir, "plugin.json"), []byte(mfJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	prev, err := s.sup.plugins.PreviewInstall(context.Background(), srcDir, "")
	if err != nil {
		t.Fatalf("PreviewInstall: %v", err)
	}
	if len(prev.Plugins) != 1 || prev.Plugins[0].Sidebar == nil || prev.Plugins[0].Sidebar.Title != "Preview" || prev.Plugins[0].Sidebar.Path != "/plugins/preview-sb/ui" {
		t.Fatalf("unexpected preview sidebar metadata: %+v", prev.Plugins)
	}
}
