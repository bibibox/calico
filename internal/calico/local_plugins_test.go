package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func newTestPluginServer(t *testing.T) (*Server, string, string) {
	t.Helper()
	home := t.TempDir()
	calicoDir := filepath.Join(home, ".calico")
	if err := os.MkdirAll(calicoDir, 0o700); err != nil {
		t.Fatal(err)
	}
	s := &Server{
		token:   "test-token",
		home:    home,
		dataDir: calicoDir,
	}
	sp, err := newSuper(s, calicoDir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	t.Cleanup(func() {
		if sp.db != nil {
			_ = sp.db.Close()
		}
	})
	s.sup = sp
	return s, home, calicoDir
}

func doPluginReq(t *testing.T, handler http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rdr *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(b)
	} else {
		rdr = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rdr)
	req.Header.Set("Authorization", "Bearer test-token")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func writeTestExecutable(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeExecFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestLocalPluginManifestValidation(t *testing.T) {
	t.Parallel()

	minVal := 1.0
	maxVal := 120.0
	valid := LocalPluginManifest{
		ID:          "custom-chat-bridge",
		Name:        "Custom Chat Bridge",
		Description: "Polls local channels and forwards matched commands.",
		Kind:        "service",
		Version:     "0.4.2",
		Icon:        "chat",
		StatusCmd:   []string{"${PLUGIN_DIR}/bin/ctl", "status", "--json"},
		StartCmd:    []string{"${PLUGIN_DIR}/bin/ctl", "start"},
		StopCmd:     []string{"${PLUGIN_DIR}/bin/ctl", "stop"},
		Logs:        &LocalPluginLogsSpec{Type: "file", Path: "${PLUGIN_DIR}/bridge.log", TailLines: 120},
		ConfigSchema: []LocalPluginField{
			{Key: "poll_interval_sec", Label: "Poll interval", Type: "number", Min: &minVal, Max: &maxVal, Default: 3},
			{Key: "webhook_secret", Label: "Secret", Type: "secret", Env: "CHAT_SECRET", Target: "config"},
		},
	}
	if err := validateLocalPluginManifest(&valid, "custom-chat-bridge"); err != nil {
		t.Fatalf("expected valid manifest, got error: %v", err)
	}
	if valid.ConfigSchema[1].Target != "" {
		t.Fatalf("secret field target must be forced empty, got %q", valid.ConfigSchema[1].Target)
	}

	badCases := []struct {
		name string
		mod  func(m *LocalPluginManifest)
		want string
	}{
		{"reserved id", func(m *LocalPluginManifest) { m.ID = "github" }, "reserved"},
		{"invalid id chars", func(m *LocalPluginManifest) { m.ID = "../evil" }, "invalid plugin id"},
		{"invalid kind", func(m *LocalPluginManifest) { m.Kind = "daemon" }, "invalid kind"},
		{"invalid version", func(m *LocalPluginManifest) { m.Version = "latest" }, "invalid version"},
		{"shell metachar in argv0", func(m *LocalPluginManifest) { m.StartCmd = []string{"sh -c evil"} }, "forbidden shell"},
		{"unknown var in argv0", func(m *LocalPluginManifest) { m.StartCmd = []string{"${EVIL}/bin"} }, "forbidden shell"},
		{"newline injection in arg", func(m *LocalPluginManifest) { m.StatusCmd = []string{"echo", "ok\nrm -rf /"} }, "control character"},
		{"path traversal config_file", func(m *LocalPluginManifest) { m.ConfigFile = "../../etc/passwd" }, "path traversal"},
		{"path traversal provider_file", func(m *LocalPluginManifest) { m.ProviderFile = "../providers/x.json" }, "path traversal"},
		{"path traversal logs path", func(m *LocalPluginManifest) { m.Logs = &LocalPluginLogsSpec{Type: "file", Path: "../../../etc/shadow"} }, "path traversal"},
		{"select without options", func(m *LocalPluginManifest) {
			m.ConfigSchema = []LocalPluginField{{Key: "mode", Label: "Mode", Type: "select"}}
		}, "requires options"},
		{"bad secret env", func(m *LocalPluginManifest) {
			m.ConfigSchema = []LocalPluginField{{Key: "tok", Label: "Token", Type: "secret", Env: "BAD-ENV"}}
		}, "invalid env"},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			cp := valid
			cp.ConfigSchema = append([]LocalPluginField(nil), valid.ConfigSchema...)
			tc.mod(&cp)
			err := validateLocalPluginManifest(&cp, "")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestLocalPluginSecurityGuards(t *testing.T) {
	t.Parallel()
	s, home, calicoDir := newTestPluginServer(t)
	h := s.Routes()

	// 1) Source URL validation rejects http://, file://, ext::, flag injection, relative paths.
	badSources := []string{
		"http://example.com/repo.git",
		"file:///tmp/repo",
		"ext::sh -c touch% /tmp/pwn",
		"git://example.com/repo.git",
		"--upload-pack=evil",
		"relative/path/without/root",
		"/nonexistent/path/for/test",
	}
	for _, src := range badSources {
		rec := doPluginReq(t, h, "POST", "/api/super/plugins/install/preview", map[string]any{"source": src})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("source %q: expected 400, got %d (%s)", src, rec.Code, rec.Body.String())
		}
	}

	// 2) Group/world-writable plugin.json refuses command execution and surfaces chmod go-w error.
	plugDir := filepath.Join(calicoDir, "plugins", "unsafe-perm")
	if err := os.MkdirAll(plugDir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(home, "should-not-exist")
	ctl := filepath.Join(plugDir, "ctl.sh")
	writeTestExecutable(t, ctl, "#!/bin/sh\ntouch "+marker+"\nexit 0\n")
	mfPath := filepath.Join(plugDir, "plugin.json")
	mfBytes := []byte(`{
		"id": "unsafe-perm",
		"name": "Unsafe Perm",
		"description": "Plugin with world-writable manifest",
		"kind": "service",
		"version": "0.1.0",
		"status_cmd": ["${PLUGIN_DIR}/ctl.sh"],
		"start_cmd": ["${PLUGIN_DIR}/ctl.sh"]
	}`)
	if err := os.WriteFile(mfPath, mfBytes, 0o666); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(mfPath, 0o666); err != nil {
		t.Fatal(err)
	}

	rec := doPluginReq(t, h, "GET", "/api/super/plugins?refresh=1", nil)
	if rec.Code != 200 {
		t.Fatalf("list status %d: %s", rec.Code, rec.Body.String())
	}
	var listResp LocalPluginsListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Plugins) != 1 || listResp.Plugins[0].State != "error" || !strings.Contains(listResp.Plugins[0].Error, "chmod go-w") {
		t.Fatalf("expected chmod go-w error state, got %+v", listResp.Plugins)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("status_cmd must NOT execute when plugin.json is world-writable")
	}
	actRec := doPluginReq(t, h, "POST", "/api/super/plugins/unsafe-perm/action", map[string]any{"action": "start"})
	if actRec.Code != http.StatusBadRequest {
		t.Fatalf("action on world-writable plugin: expected 400, got %d (%s)", actRec.Code, actRec.Body.String())
	}

	// 3) Redaction scrubs registered secrets, Bearer tokens, key=value secrets, and PEM keys.
	if err := s.sup.secrets.Update("plugin:demo", map[string]string{"tok": "super_secret_registered_value_99"}); err != nil {
		t.Fatal(err)
	}
	raw := "ok super_secret_registered_value_99 Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.abcdef token=my_inline_tok_123 -----BEGIN RSA PRIVATE KEY-----\nMIIE...\n-----END RSA PRIVATE KEY-----"
	redacted := redactPluginText(s.sup.secrets, raw)
	for _, leaked := range []string{"super_secret_registered_value_99", "eyJhbGciOiJIUzI1NiJ9", "my_inline_tok_123", "MIIE..."} {
		if strings.Contains(redacted, leaked) {
			t.Fatalf("redaction leaked %q in %q", leaked, redacted)
		}
	}
}

func TestLocalPluginServiceLifecycleConfigLogsAPI(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)
	h := s.Routes()

	plugDir := filepath.Join(calicoDir, "plugins", "demo-svc")
	stateFile := filepath.Join(plugDir, "running.state")
	logFile := filepath.Join(plugDir, "service.log")
	envDump := filepath.Join(plugDir, "last-env.txt")
	ctlPath := filepath.Join(plugDir, "ctl.sh")

	script := `#!/bin/sh
STATE_FILE="` + stateFile + `"
LOG_FILE="` + logFile + `"
ENV_DUMP="` + envDump + `"
case "$1" in
  status)
    if [ -f "$STATE_FILE" ]; then
      printf '{"state":"running","summary":"PID 41820 · Bearer leak_should_redact_12345","pid":41820,"uptime_sec":3600}\n'
      exit 0
    else
      printf '{"state":"stopped","summary":"service stopped"}\n'
      exit 3
    fi
    ;;
  start)
    echo "started" > "$STATE_FILE"
    printf 'SECRET=%s CFG=%s\n' "$DEMO_API_SECRET" "$CALICO_CONFIG_FILE" > "$ENV_DUMP"
    echo "2026-12-01 INFO started token=raw_tok_987654321 secret=$DEMO_API_SECRET" >> "$LOG_FILE"
    echo "started ok"
    exit 0
    ;;
  stop)
    rm -f "$STATE_FILE"
    echo "2026-12-01 INFO stopped" >> "$LOG_FILE"
    echo "stopped ok"
    exit 0
    ;;
esac
exit 1
`
	writeTestExecutable(t, ctlPath, script)
	mf := `{
		"id": "demo-svc",
		"name": "Demo Service",
		"subtitle": "Local polling sidecar",
		"description": "Generic local service plugin for unit testing.",
		"kind": "service",
		"version": "1.2.3",
		"icon": "chat",
		"status_cmd": ["${PLUGIN_DIR}/ctl.sh", "status"],
		"start_cmd": ["${PLUGIN_DIR}/ctl.sh", "start"],
		"stop_cmd": ["${PLUGIN_DIR}/ctl.sh", "stop"],
		"logs": { "type": "file", "path": "${PLUGIN_DIR}/service.log", "tail_lines": 50 },
		"config_schema": [
			{ "key": "poll_interval", "label": "Poll Interval", "type": "number", "default": 5, "min": 1, "max": 60 },
			{ "key": "allow_self", "label": "Self Only", "type": "boolean", "default": true },
			{ "key": "prefixes", "label": "Prefixes", "type": "string_list", "default": ["/c"] },
			{ "key": "mode", "label": "Mode", "type": "select", "default": "direct", "options": [{"value":"direct","label":"Direct"},{"value":"webhook","label":"Webhook"}] },
			{ "key": "api_secret", "label": "API Secret", "type": "secret", "env": "DEMO_API_SECRET" }
		]
	}`
	if err := os.WriteFile(filepath.Join(plugDir, "plugin.json"), []byte(mf), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1) Initial list shows stopped (disabled).
	rec := doPluginReq(t, h, "GET", "/api/super/plugins?refresh=1", nil)
	if rec.Code != 200 {
		t.Fatalf("GET /api/super/plugins -> %d: %s", rec.Code, rec.Body.String())
	}
	var listResp LocalPluginsListResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &listResp)
	if len(listResp.Plugins) != 1 || listResp.Plugins[0].State != "disabled" || listResp.Summary.Total != 1 || listResp.Summary.Stopped != 1 {
		t.Fatalf("unexpected initial list: %+v", listResp)
	}
	if !listResp.Plugins[0].Capabilities.Start || !listResp.Plugins[0].Capabilities.Restart || !listResp.Plugins[0].Capabilities.Logs {
		t.Fatalf("expected start/restart/logs capabilities, got %+v", listResp.Plugins[0].Capabilities)
	}

	// 2) Save config + secret; verify zero plaintext secret in response and config.json.
	cfgSave := LocalPluginConfigSaveRequest{
		Values: map[string]any{
			"poll_interval": 15,
			"allow_self":    false,
			"prefixes":      []string{"/calico", "/c"},
			"mode":          "webhook",
		},
		Secrets: map[string]string{
			"api_secret": "ultra_secret_token_xyz_789",
		},
	}
	rec = doPluginReq(t, h, "POST", "/api/super/plugins/demo-svc/config", cfgSave)
	if rec.Code != 200 {
		t.Fatalf("POST config -> %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "ultra_secret_token_xyz_789") {
		t.Fatalf("POST config response echoed plaintext secret!")
	}
	// Check config.json permissions & content.
	cfgPath := filepath.Join(plugDir, "config.json")
	fi, err := os.Stat(cfgPath)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("config.json must have mode 0600, err=%v mode=%v", err, fi)
	}
	rawCfg, _ := os.ReadFile(cfgPath)
	if strings.Contains(string(rawCfg), "ultra_secret_token_xyz_789") || strings.Contains(string(rawCfg), "api_secret") {
		t.Fatalf("config.json must never contain secret key/value: %s", string(rawCfg))
	}

	// GET config returns secret_set: true and never plaintext.
	rec = doPluginReq(t, h, "GET", "/api/super/plugins/demo-svc/config", nil)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "ultra_secret_token_xyz_789") {
		t.Fatalf("GET config failed or leaked secret: %d %s", rec.Code, rec.Body.String())
	}
	var cfgResp LocalPluginConfigResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &cfgResp)
	if !cfgResp.SecretSet["api_secret"] {
		t.Fatalf("expected secret_set.api_secret=true, got %+v", cfgResp.SecretSet)
	}

	// Validation error on out-of-range number.
	badCfg := doPluginReq(t, h, "POST", "/api/super/plugins/demo-svc/config", map[string]any{
		"values": map[string]any{"poll_interval": 999},
	})
	if badCfg.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on out-of-range number, got %d", badCfg.Code)
	}

	// 3) Start action injects secret env, transitions to connected, and redacts summary.
	rec = doPluginReq(t, h, "POST", "/api/super/plugins/demo-svc/action", map[string]any{"action": "start"})
	if rec.Code != 200 {
		t.Fatalf("start action -> %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "leak_should_redact_12345") || strings.Contains(rec.Body.String(), "ultra_secret_token_xyz_789") {
		t.Fatalf("start action leaked secret in response: %s", rec.Body.String())
	}
	dumped, _ := os.ReadFile(envDump)
	if !strings.Contains(string(dumped), "SECRET=ultra_secret_token_xyz_789") {
		t.Fatalf("expected DEMO_API_SECRET injected into start_cmd env, got %q", string(dumped))
	}

	// 4) Logs endpoint returns redacted lines.
	rec = doPluginReq(t, h, "GET", "/api/super/plugins/demo-svc/logs?lines=20", nil)
	if rec.Code != 200 {
		t.Fatalf("logs -> %d: %s", rec.Code, rec.Body.String())
	}
	var logsResp LocalPluginLogsResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &logsResp)
	joinedLogs := strings.Join(logsResp.Lines, "\n")
	if len(logsResp.Lines) == 0 {
		t.Fatalf("expected non-empty logs")
	}
	if strings.Contains(joinedLogs, "raw_tok_987654321") || strings.Contains(joinedLogs, "ultra_secret_token_xyz_789") {
		t.Fatalf("logs leaked secrets: %s", joinedLogs)
	}

	// 5) Restart (stop+start fallback) & stop actions.
	rec = doPluginReq(t, h, "POST", "/api/super/plugins/demo-svc/action", map[string]any{"action": "restart"})
	if rec.Code != 200 {
		t.Fatalf("restart -> %d: %s", rec.Code, rec.Body.String())
	}
	rec = doPluginReq(t, h, "POST", "/api/super/plugins/demo-svc/action", map[string]any{"action": "stop"})
	if rec.Code != 200 {
		t.Fatalf("stop -> %d: %s", rec.Code, rec.Body.String())
	}

	// 6) Clear secret removes key from SecretStore.
	rec = doPluginReq(t, h, "POST", "/api/super/plugins/demo-svc/config", map[string]any{
		"clear_secrets": []string{"api_secret"},
	})
	if rec.Code != 200 {
		t.Fatalf("clear secret -> %d: %s", rec.Code, rec.Body.String())
	}
	if s.sup.secrets.HasKey("plugin:demo-svc", "api_secret") {
		t.Fatalf("expected api_secret cleared from secrets.json")
	}

	// 7) Super snapshot includes plugins_summary.
	snapRec := doPluginReq(t, h, "GET", "/api/super", nil)
	if snapRec.Code != 200 {
		t.Fatalf("GET /api/super -> %d", snapRec.Code)
	}
	var snap map[string]any
	_ = json.Unmarshal(snapRec.Body.Bytes(), &snap)
	if snap["plugins_summary"] == nil {
		t.Fatalf("expected plugins_summary in /api/super snapshot")
	}
}

func TestLocalPluginInstallUpdateUninstallAndLegacyCompat(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)
	h := s.Routes()

	// 1) Seed legacy ~/.calico/providers/legacy-git.json and ~/.calico/agents/legacy-acp.json
	if err := os.MkdirAll(filepath.Join(calicoDir, "providers"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(calicoDir, "agents"), 0o700); err != nil {
		t.Fatal(err)
	}
	legacyProv := `{"kind":"legacy-git","name":"Legacy Git","probe":{"cmd":["sh","-c","echo ok"]},"poll_cmd":["echo","[]"]}`
	if err := os.WriteFile(filepath.Join(calicoDir, "providers", "legacy-git.json"), []byte(legacyProv), 0o600); err != nil {
		t.Fatal(err)
	}
	legacyAgent := `{"id":"legacy-acp","label":"Legacy ACP","protocol":"acp","command":"sh"}`
	if err := os.WriteFile(filepath.Join(calicoDir, "agents", "legacy-acp.json"), []byte(legacyAgent), 0o600); err != nil {
		t.Fatal(err)
	}

	rec := doPluginReq(t, h, "GET", "/api/super/plugins?refresh=1", nil)
	var listResp LocalPluginsListResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &listResp)
	if len(listResp.Plugins) != 2 {
		t.Fatalf("expected 2 legacy projected plugins, got %+v", listResp.Plugins)
	}
	for _, p := range listResp.Plugins {
		if !p.ReadOnly || p.LegacySource == "" {
			t.Fatalf("expected read-only legacy projection, got %+v", p)
		}
	}
	// Deleting a read-only legacy projection must return 409 Conflict with file hint.
	delRec := doPluginReq(t, h, "DELETE", "/api/super/plugins/legacy-git", nil)
	if delRec.Code != http.StatusConflict || !strings.Contains(delRec.Body.String(), "legacy-git.json") {
		t.Fatalf("expected 409 with path for legacy delete, got %d %s", delRec.Code, delRec.Body.String())
	}

	// 2) Create a multi-plugin pack source directory (calico-plugins.json) with a bridge plugin + service plugin.
	srcRoot := t.TempDir()
	packJSON := `{"plugins":["a/plugin.json","b/plugin.json"]}`
	if err := os.WriteFile(filepath.Join(srcRoot, "calico-plugins.json"), []byte(packJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	aDir := filepath.Join(srcRoot, "a")
	bDir := filepath.Join(srcRoot, "b")
	_ = os.MkdirAll(aDir, 0o755)
	_ = os.MkdirAll(bDir, 0o755)

	writeTestExecutable(t, filepath.Join(aDir, "install.sh"), "#!/bin/sh\necho installed_ok > \"${CALICO_PLUGIN_DIR}/installed.marker\"\n")
	mfA := `{
		"id": "pack-svc",
		"name": "Pack Service",
		"description": "Installed via multi-plugin pack.",
		"kind": "service",
		"version": "1.0.0",
		"install_cmd": ["${PLUGIN_DIR}/install.sh"],
		"config_schema": [{"key":"endpoint","label":"Endpoint","type":"string","default":"http://127.0.0.1:9000"}]
	}`
	_ = os.WriteFile(filepath.Join(aDir, "plugin.json"), []byte(mfA), 0o600)

	mfB := `{
		"id": "legacy-acp",
		"name": "Pack ACP Bridge",
		"description": "Authoritative bridge overriding legacy agents/legacy-acp.json.",
		"kind": "bridge",
		"version": "0.2.0",
		"agent_file": "./agent.json",
		"config_schema": [
			{"key":"BRIDGE_ENDPOINT","label":"Endpoint","type":"string","target":"agent_env","default":"http://127.0.0.1:9100"},
			{"key":"BRIDGE_KEY","label":"Key","type":"secret","env":"BRIDGE_KEY"}
		]
	}`
	_ = os.WriteFile(filepath.Join(bDir, "plugin.json"), []byte(mfB), 0o600)
	_ = os.WriteFile(filepath.Join(bDir, "agent.json"), []byte(`{"id":"legacy-acp","label":"Pack ACP Bridge","protocol":"acp","command":"sh","env":{"BRIDGE_ENDPOINT":"http://127.0.0.1:9100"}}`), 0o600)

	// Step 1: Preview does NOT execute install_cmd.
	pvRec := doPluginReq(t, h, "POST", "/api/super/plugins/install/preview", map[string]any{"source": srcRoot})
	if pvRec.Code != 200 {
		t.Fatalf("preview -> %d: %s", pvRec.Code, pvRec.Body.String())
	}
	var pvResp LocalPluginPreviewResponse
	_ = json.Unmarshal(pvRec.Body.Bytes(), &pvResp)
	if pvResp.PreviewToken == "" || len(pvResp.Plugins) != 2 {
		t.Fatalf("expected preview_token and 2 plugins, got %+v", pvResp)
	}
	if _, err := os.Stat(filepath.Join(calicoDir, "plugins", "pack-svc", "installed.marker")); err == nil {
		t.Fatalf("preview must NOT execute install_cmd")
	}

	// Step 2: Confirm install both plugins.
	instRec := doPluginReq(t, h, "POST", "/api/super/plugins/install", map[string]any{
		"preview_token": pvResp.PreviewToken,
		"selected_ids":  []string{"pack-svc", "legacy-acp"},
	})
	if instRec.Code != 200 {
		t.Fatalf("confirm install -> %d: %s", instRec.Code, instRec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(calicoDir, "plugins", "pack-svc", "installed.marker")); err != nil {
		t.Fatalf("expected install_cmd to run during confirm install: %v", err)
	}
	// Replay of one-time token must fail.
	replayRec := doPluginReq(t, h, "POST", "/api/super/plugins/install", map[string]any{
		"preview_token": pvResp.PreviewToken,
		"selected_ids":  []string{"pack-svc"},
	})
	if replayRec.Code != http.StatusBadRequest {
		t.Fatalf("replayed preview_token must return 400, got %d", replayRec.Code)
	}

	// Check authoritative override + duplicate warning for legacy-acp, and DiscoverAgentPlugins integration.
	rec = doPluginReq(t, h, "GET", "/api/super/plugins?refresh=1", nil)
	listResp = LocalPluginsListResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	var foundBridge *LocalPluginView
	for i := range listResp.Plugins {
		if listResp.Plugins[i].ID == "legacy-acp" {
			foundBridge = &listResp.Plugins[i]
		}
	}
	if foundBridge == nil || foundBridge.ReadOnly || foundBridge.DuplicateWarning == "" {
		t.Fatalf("expected authoritative legacy-acp with duplicate_warning, got %+v", foundBridge)
	}
	cat := DiscoverAgentPlugins(calicoDir)
	foundDiscovered := false
	for _, sp := range cat.Plugins {
		if sp.ID == "legacy-acp" && sp.Label == "Pack ACP Bridge" {
			foundDiscovered = true
		}
	}
	if !foundDiscovered {
		t.Fatalf("DiscoverAgentPlugins must prioritize plugins/legacy-acp/ over agents/legacy-acp.json")
	}

	// Save agent_env config on bridge plugin and verify agent.json updated without secret.
	cfgRec := doPluginReq(t, h, "POST", "/api/super/plugins/legacy-acp/config", map[string]any{
		"values":  map[string]any{"BRIDGE_ENDPOINT": "http://127.0.0.1:9222"},
		"secrets": map[string]string{"BRIDGE_KEY": "bridge_secret_abc_999"},
	})
	if cfgRec.Code != 200 {
		t.Fatalf("save bridge config -> %d: %s", cfgRec.Code, cfgRec.Body.String())
	}
	agentRaw, _ := os.ReadFile(filepath.Join(calicoDir, "plugins", "legacy-acp", "agent.json"))
	if !strings.Contains(string(agentRaw), "http://127.0.0.1:9222") || strings.Contains(string(agentRaw), "bridge_secret_abc_999") {
		t.Fatalf("unexpected agent.json after config save: %s", string(agentRaw))
	}

	// 3) Save config on pack-svc, bump version in source, update dry_run -> confirm, ensure config preserved!
	_ = doPluginReq(t, h, "POST", "/api/super/plugins/pack-svc/config", map[string]any{
		"values": map[string]any{"endpoint": "http://127.0.0.1:9999"},
	})
	mfAv2 := strings.ReplaceAll(mfA, `"1.0.0"`, `"1.1.0"`)
	_ = os.WriteFile(filepath.Join(aDir, "plugin.json"), []byte(mfAv2), 0o600)

	updDryRec := doPluginReq(t, h, "POST", "/api/super/plugins/pack-svc/update", map[string]any{"dry_run": true})
	if updDryRec.Code != 200 {
		t.Fatalf("update dry_run -> %d: %s", updDryRec.Code, updDryRec.Body.String())
	}
	var updDry LocalPluginUpdateResponse
	_ = json.Unmarshal(updDryRec.Body.Bytes(), &updDry)
	if !updDry.HasUpdate || updDry.CurrentVersion != "1.0.0" || updDry.LatestVersion != "1.1.0" || updDry.PreviewToken == "" {
		t.Fatalf("unexpected update dry_run response: %+v", updDry)
	}

	// Test TOCTOU tampering check: mutate manifest after dry_run? We'll test confirm first while intact.
	updApplyRec := doPluginReq(t, h, "POST", "/api/super/plugins/pack-svc/update", map[string]any{
		"preview_token": updDry.PreviewToken,
	})
	if updApplyRec.Code != 200 {
		t.Fatalf("update apply -> %d: %s", updApplyRec.Code, updApplyRec.Body.String())
	}
	var updApply LocalPluginUpdateResponse
	_ = json.Unmarshal(updApplyRec.Body.Bytes(), &updApply)
	if updApply.Plugin == nil || updApply.Plugin.Version != "1.1.0" {
		t.Fatalf("expected version 1.1.0 after update, got %+v", updApply)
	}
	// Config must be preserved across update.
	cfgAfterUpd, err := s.sup.plugins.GetConfig("pack-svc")
	if err != nil || cfgAfterUpd.Values["endpoint"] != "http://127.0.0.1:9999" {
		t.Fatalf("config.json not preserved on update: err=%v values=%+v", err, cfgAfterUpd.Values)
	}

	// 4) Uninstall with keep_config=1 backs up config and restores on reinstall.
	delKeep := doPluginReq(t, h, "DELETE", "/api/super/plugins/pack-svc?keep_config=1", nil)
	if delKeep.Code != 200 {
		t.Fatalf("uninstall keep_config=1 -> %d: %s", delKeep.Code, delKeep.Body.String())
	}
	if _, err := os.Stat(filepath.Join(calicoDir, "plugins", "pack-svc")); !os.IsNotExist(err) {
		t.Fatalf("expected plugin dir removed after uninstall")
	}
	// Reinstall pack-svc -> should restore backed-up endpoint!
	pv2, err := s.sup.plugins.PreviewInstall(context.Background(), aDir, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.sup.plugins.ConfirmInstall(context.Background(), LocalPluginInstallRequest{
		PreviewToken: pv2.PreviewToken,
		SelectedIDs:  []string{"pack-svc"},
	}); err != nil {
		t.Fatal(err)
	}
	cfgRestored, err := s.sup.plugins.GetConfig("pack-svc")
	if err != nil || cfgRestored.Values["endpoint"] != "http://127.0.0.1:9999" {
		t.Fatalf("expected config restored after reinstall, got %+v", cfgRestored)
	}

	// 5) Uninstall with keep_config=0 removes secrets too.
	delPurge := doPluginReq(t, h, "DELETE", "/api/super/plugins/legacy-acp?keep_config=0", nil)
	if delPurge.Code != 200 {
		t.Fatalf("uninstall keep_config=0 -> %d: %s", delPurge.Code, delPurge.Body.String())
	}
	if s.sup.secrets.HasKey("plugin:legacy-acp", "BRIDGE_KEY") {
		t.Fatalf("expected secrets cleared when keep_config=0")
	}

	// 6) Symlink uninstall unlinks symlink ONLY without deleting dev target directory.
	devTarget := t.TempDir()
	_ = os.WriteFile(filepath.Join(devTarget, "plugin.json"), []byte(`{
		"id":"sym-plug","name":"Symlink Plug","description":"Dev symlink","kind":"service","version":"0.1.0"
	}`), 0o600)
	_ = os.WriteFile(filepath.Join(devTarget, "keepme.txt"), []byte("precious"), 0o600)
	if err := os.Symlink(devTarget, filepath.Join(calicoDir, "plugins", "sym-plug")); err != nil {
		t.Fatal(err)
	}
	delSym := doPluginReq(t, h, "DELETE", "/api/super/plugins/sym-plug?keep_config=1", nil)
	if delSym.Code != 200 {
		t.Fatalf("symlink uninstall -> %d: %s", delSym.Code, delSym.Body.String())
	}
	if _, err := os.Stat(filepath.Join(devTarget, "keepme.txt")); err != nil {
		t.Fatalf("symlink uninstall must NOT delete target directory contents: %v", err)
	}

	// 7) TOCTOU manifest change between preview & confirm must fail with 409 Conflict.
	pv3Rec := doPluginReq(t, h, "POST", "/api/super/plugins/install/preview", map[string]any{"source": devTarget})
	var pv3 LocalPluginPreviewResponse
	_ = json.Unmarshal(pv3Rec.Body.Bytes(), &pv3)
	_ = os.WriteFile(filepath.Join(devTarget, "plugin.json"), []byte(`{
		"id":"sym-plug","name":"Tampered","description":"Changed after preview","kind":"service","version":"9.9.9"
	}`), 0o600)
	tamperRec := doPluginReq(t, h, "POST", "/api/super/plugins/install", map[string]any{
		"preview_token": pv3.PreviewToken,
		"selected_ids":  []string{"sym-plug"},
	})
	if tamperRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on manifest change after preview, got %d %s", tamperRec.Code, tamperRec.Body.String())
	}
}

func TestLocalPluginManagedLegacyFilesDuplicateWarning(t *testing.T) {
	t.Parallel()
	s, home, calicoDir := newTestPluginServer(t)
	h := s.Routes()

	if err := os.MkdirAll(filepath.Join(calicoDir, "providers"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(calicoDir, "agents"), 0o700); err != nil {
		t.Fatal(err)
	}
	writePlugin := func(id, manifest string) string {
		t.Helper()
		dir := filepath.Join(calicoDir, "plugins", id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(manifest), 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	// 1) Bridge plugin explicitly referencing ~/.calico/agents/managed-acp.json -> NO duplicate_warning.
	_ = os.WriteFile(filepath.Join(calicoDir, "agents", "managed-acp.json"), []byte(
		`{"id":"managed-acp","label":"Managed ACP","protocol":"acp","command":"sh"}`,
	), 0o600)
	writePlugin("managed-acp", `{
		"id": "managed-acp",
		"name": "Managed ACP",
		"description": "Bridge plugin managing legacy agent file directly.",
		"kind": "bridge",
		"version": "1.0.0",
		"agent_file": "~/.calico/agents/managed-acp.json"
	}`)

	// 2) Provider plugin explicitly referencing ~/.calico/providers/managed-git.json -> NO duplicate_warning.
	_ = os.WriteFile(filepath.Join(calicoDir, "providers", "managed-git.json"), []byte(
		`{"kind":"managed-git","name":"Managed Git","probe":{"cmd":["sh","-c","echo ok"]},"poll_cmd":["echo","[]"]}`,
	), 0o600)
	writePlugin("managed-git", `{
		"id": "managed-git",
		"name": "Managed Git",
		"description": "Provider plugin managing legacy provider file directly.",
		"kind": "provider",
		"version": "1.0.0",
		"provider_file": "~/.calico/providers/managed-git.json"
	}`)

	// 3) Bridge plugin referencing ${CALICO_DIR}/agents/envref-acp.json -> NO duplicate_warning.
	_ = os.WriteFile(filepath.Join(calicoDir, "agents", "envref-acp.json"), []byte(
		`{"id":"envref-acp","label":"EnvRef ACP","protocol":"acp","command":"sh"}`,
	), 0o600)
	writePlugin("envref-acp", `{
		"id": "envref-acp",
		"name": "EnvRef ACP",
		"description": "Bridge plugin managing agent file via CALICO_DIR placeholder.",
		"kind": "bridge",
		"version": "1.0.0",
		"agent_file": "${CALICO_DIR}/agents/envref-acp.json"
	}`)

	// 4) Bridge plugin with its own ${PLUGIN_DIR}/agent.json + legacy agents/split-acp.json -> MUST warn.
	_ = os.WriteFile(filepath.Join(calicoDir, "agents", "split-acp.json"), []byte(
		`{"id":"split-acp","label":"Legacy Split ACP","protocol":"acp","command":"sh"}`,
	), 0o600)
	splitBridgeDir := writePlugin("split-acp", `{
		"id": "split-acp",
		"name": "Split ACP",
		"description": "Bridge plugin with independent agent_file.",
		"kind": "bridge",
		"version": "1.0.0",
		"agent_file": "${PLUGIN_DIR}/agent.json"
	}`)
	_ = os.WriteFile(filepath.Join(splitBridgeDir, "agent.json"), []byte(
		`{"id":"split-acp","label":"Plugin Split ACP","protocol":"acp","command":"sh"}`,
	), 0o600)

	// 5) Provider plugin with its own ${PLUGIN_DIR}/provider.json + legacy providers/split-git.json -> MUST warn.
	_ = os.WriteFile(filepath.Join(calicoDir, "providers", "split-git.json"), []byte(
		`{"kind":"split-git","name":"Legacy Split Git","probe":{"cmd":["sh","-c","echo ok"]},"poll_cmd":["echo","[]"]}`,
	), 0o600)
	splitProvDir := writePlugin("split-git", `{
		"id": "split-git",
		"name": "Split Git",
		"description": "Provider plugin with independent provider_file.",
		"kind": "provider",
		"version": "1.0.0",
		"provider_file": "${PLUGIN_DIR}/provider.json"
	}`)
	_ = os.WriteFile(filepath.Join(splitProvDir, "provider.json"), []byte(
		`{"kind":"split-git","name":"Plugin Split Git","probe":{"cmd":["sh","-c","echo ok"]},"poll_cmd":["echo","[]"]}`,
	), 0o600)

	// 6) Provider plugin with inline provider (no provider_file) + legacy providers/inline-git.json -> MUST warn.
	_ = os.WriteFile(filepath.Join(calicoDir, "providers", "inline-git.json"), []byte(
		`{"kind":"inline-git","name":"Legacy Inline Git","probe":{"cmd":["sh","-c","echo ok"]},"poll_cmd":["echo","[]"]}`,
	), 0o600)
	writePlugin("inline-git", `{
		"id": "inline-git",
		"name": "Inline Git",
		"description": "Provider plugin with inline spec.",
		"kind": "provider",
		"version": "1.0.0",
		"provider": {"kind":"inline-git","name":"Inline Git","probe":{"cmd":["sh","-c","echo ok"]},"poll_cmd":["echo","[]"]}
	}`)

	// 7) Bridge plugin omitting agent_file + legacy agents/unmanaged-acp.json -> MUST warn.
	_ = os.WriteFile(filepath.Join(calicoDir, "agents", "unmanaged-acp.json"), []byte(
		`{"id":"unmanaged-acp","label":"Legacy Unmanaged","protocol":"acp","command":"sh"}`,
	), 0o600)
	writePlugin("unmanaged-acp", `{
		"id": "unmanaged-acp",
		"name": "Unmanaged ACP",
		"description": "Bridge plugin without agent_file.",
		"kind": "bridge",
		"version": "1.0.0"
	}`)

	rec := doPluginReq(t, h, "GET", "/api/super/plugins?refresh=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/plugins -> %d: %s", rec.Code, rec.Body.String())
	}
	var listResp LocalPluginsListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	byID := map[string]LocalPluginView{}
	for _, p := range listResp.Plugins {
		byID[p.ID] = p
	}

	for _, id := range []string{"managed-acp", "managed-git", "envref-acp"} {
		p, ok := byID[id]
		if !ok {
			t.Fatalf("missing plugin %q in /api/super/plugins", id)
		}
		if p.DuplicateWarning != "" {
			t.Fatalf("plugin %q referencing managed legacy file should have empty duplicate_warning, got %q", id, p.DuplicateWarning)
		}
	}
	for _, tc := range []struct {
		id   string
		want string
	}{
		{"split-acp", "~/.calico/agents/split-acp.json"},
		{"split-git", "~/.calico/providers/split-git.json"},
		{"inline-git", "~/.calico/providers/inline-git.json"},
		{"unmanaged-acp", "~/.calico/agents/unmanaged-acp.json"},
	} {
		p, ok := byID[tc.id]
		if !ok {
			t.Fatalf("missing plugin %q in /api/super/plugins", tc.id)
		}
		if p.DuplicateWarning == "" || !strings.Contains(p.DuplicateWarning, tc.want) {
			t.Fatalf("plugin %q expected duplicate_warning containing %q, got %q", tc.id, tc.want, p.DuplicateWarning)
		}
	}

	// Verify DiscoverAgentPlugins & /api/agent-plugins work with "~/.calico/agents/..." without errors
	// and expose accurate source_file paths.
	cat := DiscoverAgentPlugins(calicoDir)
	if len(cat.Errors) != 0 {
		t.Fatalf("DiscoverAgentPlugins returned unexpected errors: %+v", cat.Errors)
	}
	agentByID := map[string]*AgentPluginSpec{}
	for _, sp := range cat.Plugins {
		agentByID[sp.ID] = sp
	}
	if sp := agentByID["managed-acp"]; sp == nil || sp.SourceFile != "agents/managed-acp.json" {
		t.Fatalf("managed-acp spec = %+v, want source_file=agents/managed-acp.json", sp)
	}
	if sp := agentByID["split-acp"]; sp == nil || sp.Label != "Plugin Split ACP" || sp.SourceFile != "plugins/split-acp/agent.json" {
		t.Fatalf("split-acp spec = %+v, want Plugin Split ACP from plugins/split-acp/agent.json", sp)
	}

	// Verify DiscoverCLIProviders loads managed-git cleanly via ~/.calico/providers/... without duplicates.
	provs := DiscoverCLIProviders(calicoDir)
	provCount := map[string]int{}
	for _, p := range provs {
		provCount[p.Name()]++
	}
	if provCount["managed-git"] != 1 || provCount["split-git"] != 1 || provCount["inline-git"] != 1 {
		t.Fatalf("unexpected CLIProvider discovery counts: %+v", provCount)
	}

	// Verify symlinked home directory (e.g. /home/user -> /srv/home/user) still matches managed files.
	symParent := t.TempDir()
	homeLink := filepath.Join(symParent, "home-link")
	if err := os.Symlink(home, homeLink); err != nil {
		t.Fatal(err)
	}
	symMgr := newLocalPluginManager(calicoDir, homeLink, nil, nil, nil)
	symItems, symErrs := symMgr.discover()
	if len(symErrs) != 0 {
		t.Fatalf("symlinked home discover errors: %+v", symErrs)
	}
	for _, it := range symItems {
		if (it.id == "managed-acp" || it.id == "managed-git") && it.duplicateWarning != "" {
			t.Fatalf("symlinked home: plugin %q should have empty duplicateWarning, got %q", it.id, it.duplicateWarning)
		}
		if (it.id == "split-acp" || it.id == "split-git") && it.duplicateWarning == "" {
			t.Fatalf("symlinked home: plugin %q should keep duplicateWarning", it.id)
		}
	}

	// Verify disabling a bridge or provider plugin does not silently fall back to legacy files.
	if err := writeLocalPluginMeta(filepath.Join(calicoDir, "plugins", "managed-acp"), LocalPluginMeta{Disabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := writeLocalPluginMeta(filepath.Join(calicoDir, "plugins", "managed-git"), LocalPluginMeta{Disabled: true}); err != nil {
		t.Fatal(err)
	}
	for _, sp := range DiscoverAgentPlugins(calicoDir).Plugins {
		if sp.ID == "managed-acp" {
			t.Fatalf("disabled bridge plugin managed-acp must not resurrect from legacy agents/")
		}
	}
	for _, p := range DiscoverCLIProviders(calicoDir) {
		if p.Name() == "managed-git" {
			t.Fatalf("disabled provider plugin managed-git must not resurrect from legacy providers/")
		}
	}
}

func TestLocalPluginWebURLValidation(t *testing.T) {
	t.Parallel()

	goodCases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"http://127.0.0.1:8080", "http://127.0.0.1:8080"},
		{"http://localhost:3000/dashboard?tab=1#live", "http://localhost:3000/dashboard?tab=1#live"},
		{"https://dashboard.example.com/app", "https://dashboard.example.com/app"},
		{"HTTP://localhost:9000/ui", "http://localhost:9000/ui"},
		{"HTTPS://Example.com/A%20B", "https://Example.com/A%20B"},
		{"http://[::1]:8080/", "http://[::1]:8080/"},
	}
	for _, tc := range goodCases {
		got, err := validatePluginWebURL(tc.in)
		if err != nil {
			t.Fatalf("validatePluginWebURL(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("validatePluginWebURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	badCases := []string{
		"javascript:alert(1)",
		"  JavaScript:alert(document.cookie)",
		"java\tscript:alert(1)",
		"data:text/html,<script>alert(1)</script>",
		"file:///etc/passwd",
		"vbscript:msgbox(1)",
		"//evil.example.com/path",
		"/relative/path",
		"http:evil.example.com",
		"http://",
		"http://:8080",
		"https://user:pass@example.com/",
		"https://example.com/a\nb",
		"https://example.com/a b",
	}
	for _, raw := range badCases {
		if got, err := validatePluginWebURL(raw); err == nil {
			t.Fatalf("validatePluginWebURL(%q) expected error, got %q", raw, got)
		}
	}

	// Verify validateLocalPluginManifest accepts valid web_url and rejects malicious schemes.
	base := LocalPluginManifest{
		ID:          "web-url-demo",
		Name:        "Web URL Demo",
		Description: "Plugin with optional web_url.",
		Kind:        "service",
		Version:     "1.0.0",
		WebURL:      "HTTPS://localhost:8443/panel",
	}
	if err := validateLocalPluginManifest(&base, "web-url-demo"); err != nil {
		t.Fatalf("valid web_url manifest rejected: %v", err)
	}
	if base.WebURL != "https://localhost:8443/panel" {
		t.Fatalf("normalized web_url = %q, want %q", base.WebURL, "https://localhost:8443/panel")
	}

	for _, bad := range []string{"javascript:alert(1)", "data:text/html,hi", "file:///tmp/x"} {
		badMF := base
		badMF.WebURL = bad
		if err := validateLocalPluginManifest(&badMF, "web-url-demo"); err == nil {
			t.Fatalf("manifest with web_url=%q must be rejected", bad)
		}
	}
}

func TestLocalPluginWebURLAPIAndDynamicOverride(t *testing.T) {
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

	// 1) Static valid https web_url from plugin.json
	writeManifest("static-https", `{
		"id": "static-https",
		"name": "Static HTTPS",
		"description": "Plugin with static https web_url",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "https://dashboard.example.com/app"
	}`, 0o644)

	// 2) Dynamic override from status_cmd overrides manifest web_url
	dynDir := writeManifest("dynamic-http", `{
		"id": "dynamic-http",
		"name": "Dynamic HTTP",
		"description": "Plugin with dynamic web_url override",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "http://127.0.0.1:8000",
		"status_cmd": ["${PLUGIN_DIR}/ctl.sh"]
	}`, 0o644)
	writeTestExecutable(t, filepath.Join(dynDir, "ctl.sh"),
		"#!/bin/sh\nprintf '{\"state\":\"running\",\"summary\":\"listening :9123\",\"web_url\":\"http://127.0.0.1:9123/panel\"}\\n'\nexit 0\n")

	// 3) Dynamic-only web_url (manifest has none)
	dynOnlyDir := writeManifest("dynamic-only", `{
		"id": "dynamic-only",
		"name": "Dynamic Only",
		"description": "Plugin with status_cmd web_url only",
		"kind": "service",
		"version": "1.0.0",
		"status_cmd": ["${PLUGIN_DIR}/ctl.sh"]
	}`, 0o644)
	writeTestExecutable(t, filepath.Join(dynOnlyDir, "ctl.sh"),
		"#!/bin/sh\nprintf '{\"state\":\"running\",\"web_url\":\"http://localhost:4567\"}\\n'\nexit 0\n")

	// 4) Malicious status_cmd web_url without fallback must be dropped completely
	evilDynDir := writeManifest("dynamic-evil", `{
		"id": "dynamic-evil",
		"name": "Dynamic Evil",
		"description": "Plugin emitting javascript: web_url from status_cmd",
		"kind": "service",
		"version": "1.0.0",
		"status_cmd": ["${PLUGIN_DIR}/ctl.sh"]
	}`, 0o644)
	writeTestExecutable(t, filepath.Join(evilDynDir, "ctl.sh"),
		"#!/bin/sh\nprintf '{\"state\":\"running\",\"web_url\":\"javascript:alert(1)\"}\\n'\nexit 0\n")

	// 5) Malicious status_cmd web_url with valid manifest fallback keeps validated manifest URL
	evilFallbackDir := writeManifest("dynamic-evil-fb", `{
		"id": "dynamic-evil-fb",
		"name": "Dynamic Evil Fallback",
		"description": "Plugin emitting data: web_url with valid static fallback",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "https://safe.example.com/ui",
		"status_cmd": ["${PLUGIN_DIR}/ctl.sh"]
	}`, 0o644)
	writeTestExecutable(t, filepath.Join(evilFallbackDir, "ctl.sh"),
		"#!/bin/sh\nprintf '{\"state\":\"running\",\"web_url\":\"data:text/html,<script>alert(1)</script>\"}\\n'\nexit 0\n")

	// 6) Malicious manifest web_url fails validation and is rejected into load errors
	writeManifest("manifest-evil", `{
		"id": "manifest-evil",
		"name": "Manifest Evil",
		"description": "Plugin declaring javascript: in plugin.json",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "javascript:alert(1)"
	}`, 0o644)

	// 7) No web_url at all
	writeManifest("plain-plugin", `{
		"id": "plain-plugin",
		"name": "Plain Plugin",
		"description": "Plugin without web_url",
		"kind": "service",
		"version": "1.0.0"
	}`, 0o644)

	// 8) World-writable manifest suppresses web_url exposure
	writeManifest("unsafe-perm-web", `{
		"id": "unsafe-perm-web",
		"name": "Unsafe Perm Web",
		"description": "World-writable manifest should suppress web_url",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "https://untrusted.example.com"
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

	wantURLs := map[string]string{
		"static-https":    "https://dashboard.example.com/app",
		"dynamic-http":    "http://127.0.0.1:9123/panel",
		"dynamic-only":    "http://localhost:4567",
		"dynamic-evil":    "",
		"dynamic-evil-fb": "https://safe.example.com/ui",
		"plain-plugin":    "",
		"unsafe-perm-web": "",
	}
	for id, want := range wantURLs {
		p, ok := byID[id]
		if !ok {
			t.Fatalf("missing plugin %q in response (plugins=%+v, errors=%+v)", id, listResp.Plugins, listResp.Errors)
		}
		if p.WebURL != want {
			t.Fatalf("plugin %q WebURL = %q, want %q", id, p.WebURL, want)
		}
	}
	if _, leaked := byID["manifest-evil"]; leaked {
		t.Fatalf("manifest-evil with javascript: web_url must not load into plugins list")
	}
	foundEvilErr := false
	for _, e := range listResp.Errors {
		if e.ID == "manifest-evil" && strings.Contains(e.Error, "web_url") {
			foundEvilErr = true
			break
		}
	}
	if !foundEvilErr {
		t.Fatalf("expected load error for manifest-evil mentioning web_url, got %+v", listResp.Errors)
	}

	// Ensure omitempty keeps plain-plugin JSON free of "web_url"
	rawPluginBytes, err := json.Marshal(byID["plain-plugin"])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawPluginBytes), `"web_url"`) {
		t.Fatalf("plain-plugin JSON must omit empty web_url, got %s", string(rawPluginBytes))
	}

	// Security Diff tracks web_url added / changed / removed
	oldMF := LocalPluginManifest{ID: "diff-web", Name: "Diff Web", Description: "d", Kind: "service", Version: "1.0.0"}
	addedMF := oldMF
	addedMF.WebURL = "http://127.0.0.1:8080"
	dAdd := s.sup.plugins.computePluginManifestDiff(&oldMF, &addedMF)
	if !dAdd.HasChanges || len(dAdd.Changes) != 1 || dAdd.Changes[0].Field != "web_url" || dAdd.Changes[0].Category != "web_url_added" {
		t.Fatalf("expected web_url_added diff, got %+v", dAdd)
	}

	changedMF := addedMF
	changedMF.WebURL = "https://dashboard.example.com"
	dChg := s.sup.plugins.computePluginManifestDiff(&addedMF, &changedMF)
	if !dChg.HasChanges || len(dChg.Changes) != 1 || dChg.Changes[0].Field != "web_url" || dChg.Changes[0].Category != "web_url_changed" || dChg.Changes[0].Severity != "medium" {
		t.Fatalf("expected medium web_url_changed diff, got %+v", dChg)
	}

	dRem := s.sup.plugins.computePluginManifestDiff(&changedMF, &oldMF)
	if !dRem.HasChanges || len(dRem.Changes) != 1 || dRem.Changes[0].Field != "web_url" || dRem.Changes[0].Category != "web_url_removed" {
		t.Fatalf("expected web_url_removed diff, got %+v", dRem)
	}
}

func TestLocalPluginWebURLWebSyncContract(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..")
	read := func(rel string) string {
		t.Helper()
		b, err := readWebBundleFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(b)
	}

	for _, dir := range []string{"web"} {
		b, err := readWebAllAppJS(filepath.Join(root, dir))
		if err != nil {
			t.Fatalf("read %s app bundles: %v", dir, err)
		}
		src := string(b)
		p := dir + "/app.js+app-panels.js"
		for _, want := range []string{
			`function pluginCanOpenWeb(p)`,
			`pluginCanOpenWeb(p)`,
			`parseSafeExternalUrl(p.web_url)`,
			`class="int-web-link"`,
			`class="btn small plg-web-btn"`,
			`target="_blank" rel="noopener noreferrer"`,
			`tx("plg.openWeb"`,
			`tx("plg.openWebAria"`,
		} {
			if !strings.Contains(src, want) {
				t.Errorf("%s missing %q", p, want)
			}
		}
		if strings.Contains(src, "const pluginCanOpenWeb") || strings.Contains(src, "let pluginCanOpenWeb") {
			t.Errorf("%s must declare pluginCanOpenWeb as a hoisted function to avoid TDZ", p)
		}
	}

	css := read("web/app.css")
	for _, want := range []string{
		`.int-foot-acts`,
		`.int-web-link`,
	} {
		if !strings.Contains(css, want) {
			t.Errorf("web/app.css missing %q", want)
		}
	}

	webI18n := read("web/i18n.js")
	for _, want := range []string{
		`"plg.openWeb": "打开 ↗"`,
		`"plg.openWeb": "Open ↗"`,
		`"plg.openWebAria":`,
	} {
		if !strings.Contains(webI18n, want) {
			t.Errorf("web/i18n.js missing %q", want)
		}
	}
}

func TestLocalPluginStoppedStateKeepsWebURLAndDisabledFallback(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)
	h := s.Routes()

	// 1) Service plugin with static + dynamic web_url: API keeps web_url across
	//    stopped <-> running transitions (so CLI `calico plugin info` & dynamic
	//    override remain intact) while state/enabled accurately reflect runtime.
	svcDir := filepath.Join(calicoDir, "plugins", "svc-web")
	stateFile := filepath.Join(svcDir, "running.flag")
	ctlPath := filepath.Join(svcDir, "ctl.sh")
	writeTestExecutable(t, ctlPath, `#!/bin/sh
STATE_FILE="`+stateFile+`"
case "$1" in
  status)
    if [ -f "$STATE_FILE" ]; then
      printf '{"state":"running","summary":"listening :9234","web_url":"http://127.0.0.1:9234/live"}\n'
      exit 0
    fi
    printf '{"state":"stopped","summary":"stopped"}\n'
    exit 3
    ;;
  start)
    touch "$STATE_FILE"
    exit 0
    ;;
  stop)
    rm -f "$STATE_FILE"
    exit 0
    ;;
esac
exit 1
`)
	svcMF := `{
		"id": "svc-web",
		"name": "Service Web",
		"description": "Service plugin with static and dynamic web_url",
		"kind": "service",
		"version": "1.0.0",
		"web_url": "http://127.0.0.1:9000/default",
		"status_cmd": ["${PLUGIN_DIR}/ctl.sh", "status"],
		"start_cmd": ["${PLUGIN_DIR}/ctl.sh", "start"],
		"stop_cmd": ["${PLUGIN_DIR}/ctl.sh", "stop"]
	}`
	if err := os.WriteFile(filepath.Join(svcDir, "plugin.json"), []byte(svcMF), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2) Non-service bridge plugin with start/stop commands and NO status_cmd:
	//    stopping it must report state="disabled" and enabled=false (not "connected").
	brDir := filepath.Join(calicoDir, "plugins", "bridge-ctl")
	brCtl := filepath.Join(brDir, "ctl.sh")
	writeTestExecutable(t, brCtl, "#!/bin/sh\nexit 0\n")
	brMF := `{
		"id": "bridge-ctl",
		"name": "Bridge Ctl",
		"description": "Bridge plugin with start/stop and no status_cmd",
		"kind": "bridge",
		"version": "1.0.0",
		"web_url": "https://bridge.example.com/panel",
		"start_cmd": ["${PLUGIN_DIR}/ctl.sh", "start"],
		"stop_cmd": ["${PLUGIN_DIR}/ctl.sh", "stop"]
	}`
	if err := os.WriteFile(filepath.Join(brDir, "plugin.json"), []byte(brMF), 0o600); err != nil {
		t.Fatal(err)
	}

	getMap := func() map[string]LocalPluginView {
		t.Helper()
		rec := doPluginReq(t, h, "GET", "/api/super/plugins?refresh=1", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/super/plugins -> %d: %s", rec.Code, rec.Body.String())
		}
		var resp LocalPluginsListResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		out := make(map[string]LocalPluginView, len(resp.Plugins))
		for _, p := range resp.Plugins {
			out[p.ID] = p
		}
		return out
	}

	// Initially stopped service keeps static web_url in API payload.
	byID := getMap()
	svc := byID["svc-web"]
	if svc.State != "disabled" || svc.Enabled || svc.WebURL != "http://127.0.0.1:9000/default" {
		t.Fatalf("initial stopped svc-web = %+v, want state=disabled enabled=false web_url=http://127.0.0.1:9000/default", svc)
	}

	// Starting service flips to connected and surfaces dynamic web_url override.
	rec := doPluginReq(t, h, "POST", "/api/super/plugins/svc-web/action", map[string]any{"action": "start"})
	if rec.Code != http.StatusOK {
		t.Fatalf("start svc-web -> %d: %s", rec.Code, rec.Body.String())
	}
	var actResp struct {
		Plugin LocalPluginView `json:"plugin"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &actResp); err != nil {
		t.Fatal(err)
	}
	if actResp.Plugin.State != "connected" || !actResp.Plugin.Enabled || actResp.Plugin.WebURL != "http://127.0.0.1:9234/live" {
		t.Fatalf("started svc-web = %+v, want connected + dynamic web_url", actResp.Plugin)
	}

	// Stopping service flips back to disabled while still returning manifest web_url.
	rec = doPluginReq(t, h, "POST", "/api/super/plugins/svc-web/action", map[string]any{"action": "stop"})
	if rec.Code != http.StatusOK {
		t.Fatalf("stop svc-web -> %d: %s", rec.Code, rec.Body.String())
	}
	actResp.Plugin = LocalPluginView{}
	if err := json.Unmarshal(rec.Body.Bytes(), &actResp); err != nil {
		t.Fatal(err)
	}
	if actResp.Plugin.State != "disabled" || actResp.Plugin.Enabled || actResp.Plugin.WebURL != "http://127.0.0.1:9000/default" {
		t.Fatalf("stopped svc-web = %+v, want disabled + static web_url", actResp.Plugin)
	}

	// Bridge without status_cmd: stop -> state="disabled", enabled=false; start -> connected, enabled=true.
	rec = doPluginReq(t, h, "POST", "/api/super/plugins/bridge-ctl/action", map[string]any{"action": "stop"})
	if rec.Code != http.StatusOK {
		t.Fatalf("stop bridge-ctl -> %d: %s", rec.Code, rec.Body.String())
	}
	actResp.Plugin = LocalPluginView{}
	if err := json.Unmarshal(rec.Body.Bytes(), &actResp); err != nil {
		t.Fatal(err)
	}
	if actResp.Plugin.State != "disabled" || actResp.Plugin.Enabled || actResp.Plugin.WebURL != "https://bridge.example.com/panel" {
		t.Fatalf("stopped bridge-ctl = %+v, want state=disabled enabled=false with web_url preserved", actResp.Plugin)
	}

	rec = doPluginReq(t, h, "POST", "/api/super/plugins/bridge-ctl/action", map[string]any{"action": "start"})
	if rec.Code != http.StatusOK {
		t.Fatalf("start bridge-ctl -> %d: %s", rec.Code, rec.Body.String())
	}
	actResp.Plugin = LocalPluginView{}
	if err := json.Unmarshal(rec.Body.Bytes(), &actResp); err != nil {
		t.Fatal(err)
	}
	if actResp.Plugin.State != "connected" || !actResp.Plugin.Enabled || actResp.Plugin.WebURL != "https://bridge.example.com/panel" {
		t.Fatalf("started bridge-ctl = %+v, want state=connected enabled=true with web_url", actResp.Plugin)
	}
}

func TestLocalPluginWebOpenVisibilityVM(t *testing.T) {
	t.Parallel()
	requireNode(t)
	root := filepath.Join("..", "..")
	jsTest := `
const fs = require("fs");
const path = require("path");
const vm = require("vm");
const assert = require("assert/strict");

const rootDir = process.argv[1];
const i18nSrc = fs.readFileSync(path.join(rootDir, "web", "i18n.js"), "utf8");

function makeClassList() {
  const set = new Set();
  return {
    add: (...cs) => cs.forEach((c) => c && set.add(c)),
    remove: (...cs) => cs.forEach((c) => set.delete(c)),
    toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); return on; },
    contains: (c) => set.has(c),
    toString: () => [...set].join(" "),
  };
}

function makeEl(id = "", tagName = "DIV") {
  const listeners = new Map();
  const attrs = new Map();
  const styles = new Map();
  const el = {
    id, tagName, localName: tagName.toLowerCase(), nodeType: 1,
    hidden: false, inert: false, disabled: false, value: "", open: false, tabIndex: 0,
    textContent: "", innerHTML: "", className: "", title: "", href: "",
    scrollTop: 0, scrollHeight: 800, clientHeight: 600, scrollWidth: 800, clientWidth: 1140,
    offsetWidth: 300, offsetHeight: 60, offsetParent: {}, isConnected: true, children: [], dataset: {},
    classList: makeClassList(),
    style: {
      transform: "", opacity: "", transition: "", width: "",
      setProperty(k, v) { styles.set(k, String(v)); },
      getPropertyValue(k) { return styles.get(k) || ""; },
      removeProperty(k) { styles.delete(k); },
    },
    _qs: {}, _qsa: {},
    showModal() { this.open = true; },
    close() { this.open = false; },
    setAttribute(k, v) { attrs.set(k, String(v)); },
    getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
    removeAttribute(k) { attrs.delete(k); },
    hasAttribute(k) { return attrs.has(k); },
    addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
    removeEventListener(t, fn) { const l = listeners.get(t); if (l) listeners.set(t, l.filter((f) => f !== fn)); },
    querySelector(sel) {
      if (sel.includes("[open]")) return null;
      if (!el._qs[sel]) el._qs[sel] = makeEl(sel);
      return el._qs[sel];
    },
    querySelectorAll(sel) { return el._qsa[sel] || []; },
    closest() { return null; },
    contains(n) { return n === el; },
    matches() { return false; },
    focus() {}, blur() {},
    append() {}, appendChild(c) { return c; }, removeChild(c) { return c; }, remove() {},
    getBoundingClientRect() { return { top: 0, left: 0, right: 300, bottom: 600, width: 300, height: 600 }; },
  };
  for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
  Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
  return el;
}

async function runSuite(label, appRelPath) {
  const bundle = require(path.resolve(rootDir, "scripts/web-bundle.cjs"));
  const source = bundle.readWebAsset(path.join(rootDir, appRelPath));
  const panelsSource = bundle.readWebAsset(path.join(rootDir, appRelPath.replace(/app\.js$/, "app-panels.js")));
  const marker = "  boot();\n})();";
  assert.ok(source.includes(marker), label + ": boot marker not found");

  const storage = new Map();
  const bySel = new Map();
  function getEl(sel) {
    if (!bySel.has(sel)) {
      const id = sel.startsWith("#") ? sel.slice(1) : sel;
      const el = makeEl(id);
      el.parentElement = makeEl(id + ":parent");
      bySel.set(sel, el);
    }
    return bySel.get(sel);
  }
  const doc = {
    documentElement: makeEl("html", "HTML"),
    body: makeEl("body", "BODY"),
    hidden: false, activeElement: null, hasFocus: () => true,
    createElement: (tag) => makeEl(tag, tag.toUpperCase()),
    createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
    getElementById: (id) => getEl("#" + id),
    querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
    querySelectorAll: () => [],
    addEventListener() {}, removeEventListener() {},
  };

  let fetchHandler = async () => ({ ok: true, status: 200, headers: { get() { return ""; } }, json: async () => ({ ok: true }), text: async () => "{}" });
  const ctx = {
    console, Math, Date, JSON, Set, Map, RegExp, Error, TypeError, ReferenceError, Promise, URL, URLSearchParams,
    Object, Array, Number, String, Boolean, Symbol, BigInt,
    setTimeout: () => 0, clearTimeout() {}, setInterval: () => 0, clearInterval() {}, queueMicrotask,
    requestAnimationFrame: () => 1, cancelAnimationFrame() {},
    structuredClone: (v) => JSON.parse(JSON.stringify(v)),
    document: doc,
    location: { hash: "#/auto", origin: "http://127.0.0.1:18788", href: "http://127.0.0.1:18788/#/auto", pathname: "/", search: "" },
    history: { state: null, pushState() {}, replaceState() {}, back() {} },
    navigator: { platform: "Linux", userAgent: "NodeTest", language: "zh-CN", languages: ["zh-CN"], maxTouchPoints: 0, clipboard: { writeText: async () => {} } },
    isSecureContext: true, innerWidth: 1440, innerHeight: 900,
    scrollY: 0, scrollX: 0, scrollTo() {},
    visualViewport: { width: 1440, height: 900, offsetTop: 0, scale: 1, addEventListener() {}, removeEventListener() {} },
    CSS: { escape: (s) => String(s), supports: () => true },
    HTMLDialogElement: { prototype: {} },
    Blob, Uint8Array, Uint16Array, Uint32Array, TextEncoder, TextDecoder, atob, btoa, AbortController,
    crypto: { randomUUID: () => "plg-open-test-uuid" },
    performance: { now: () => 0 },
    Event: class Event { constructor(t) { this.type = t; } },
    CustomEvent: class CustomEvent { constructor(t, d) { this.type = t; this.detail = d && d.detail; } },
    MouseEvent: class MouseEvent extends Event { constructor(t, d) { super(t); Object.assign(this, d || {}); } },
    ResizeObserver: class { observe() {} disconnect() {} unobserve() {} },
    MutationObserver: class { observe() {} disconnect() {} takeRecords() { return []; } },
    IntersectionObserver: class { observe() {} disconnect() {} unobserve() {} },
    EventSource: class { addEventListener() {} close() {} },
    Notification: class { static permission = "default"; static async requestPermission() { return "default"; } },
    localStorage: { getItem: (k) => (storage.has(k) ? storage.get(k) : null), setItem: (k, v) => storage.set(k, String(v)), removeItem: (k) => storage.delete(k) },
    matchMedia: () => ({ matches: false, media: "", onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    getSelection: () => ({ isCollapsed: true, toString: () => "" }),
    addEventListener() {}, removeEventListener() {}, dispatchEvent() {},
    fetch: (url, opts) => fetchHandler(url, opts),
  };
  ctx.window = ctx;
  ctx.globalThis = ctx;
  ctx.self = ctx;
  ctx.top = ctx;

  vm.runInNewContext(i18nSrc, ctx, { filename: "i18n.js" });
  const hook = [
    "  globalThis.__plg = {",
    "    pluginCanOpenWeb,",
    "    integrationsHTML,",
    "    togglePluginCard,",
    "    openPluginModal,",
    "    renderPluginModal,",
    "    setViewState: (v, tab, ip, gp) => { view = v; autoTab = tab; intPayload = ip; pluginsPayload = gp; },",
    "    getPluginsPayload: () => pluginsPayload,",
    "    getDraft: () => intModalDraft,",
    "    mountAppPanelsIfRegistered,",
    "  };",
    "})();",
  ].join("\n");
  vm.runInNewContext(source.replace(marker, hook), ctx, { filename: label });
  vm.runInNewContext(panelsSource, ctx, { filename: label.replace(/app\.js$/, "app-panels.js") });
  ctx.__plg.mountAppPanelsIfRegistered();

  const H = ctx.__plg;
  assert.equal(typeof H.pluginCanOpenWeb, "function", label + ": pluginCanOpenWeb must exist");

  // 1. Unit matrix for pluginCanOpenWeb(p)
  const url = "http://127.0.0.1:9123/ui";
  assert.equal(H.pluginCanOpenWeb(null), false, label + ": null plugin");
  assert.equal(H.pluginCanOpenWeb({ kind: "service", state: "connected", enabled: true, web_url: "" }), false, label + ": empty url");
  assert.equal(H.pluginCanOpenWeb({ kind: "service", state: "connected", enabled: true, web_url: "javascript:alert(1)" }), false, label + ": javascript url");

  // service plugins (or capabilities.start): connected ONLY
  for (const st of ["disabled", "error", "connecting", "unconfigured", ""]) {
    assert.equal(
      H.pluginCanOpenWeb({ kind: "service", state: st, enabled: st === "error", capabilities: { start: true, stop: true, toggle: true }, web_url: url }),
      false,
      label + ": service in state=" + st + " must hide open button"
    );
  }
  assert.equal(
    H.pluginCanOpenWeb({ kind: "service", state: "connected", enabled: true, capabilities: { start: true, stop: true, toggle: true }, web_url: url }),
    true,
    label + ": connected service must show open button"
  );
  // non-service with capabilities.start behaves like service
  assert.equal(
    H.pluginCanOpenWeb({ kind: "provider", readonly: false, state: "disabled", enabled: true, capabilities: { start: true, toggle: true }, web_url: url }),
    false,
    label + ": startable provider when stopped must hide open button"
  );
  assert.equal(
    H.pluginCanOpenWeb({ kind: "provider", readonly: false, state: "error", enabled: true, capabilities: { start: true, toggle: true }, web_url: url }),
    false,
    label + ": startable provider in error must hide open button"
  );
  assert.equal(
    H.pluginCanOpenWeb({ kind: "provider", readonly: false, state: "connected", enabled: true, capabilities: { start: true, toggle: true }, web_url: url }),
    true,
    label + ": startable provider when connected must show open button"
  );

  // toggleable non-service (!readonly && capabilities.toggle): enabled === true && state !== "disabled"
  assert.equal(
    H.pluginCanOpenWeb({ kind: "provider", readonly: false, state: "connected", enabled: true, capabilities: { toggle: true }, web_url: url }),
    true,
    label + ": enabled toggleable provider must show open button"
  );
  assert.equal(
    H.pluginCanOpenWeb({ kind: "provider", readonly: false, state: "disabled", enabled: false, capabilities: { toggle: true }, web_url: url }),
    false,
    label + ": disabled toggleable provider must hide open button"
  );
  assert.equal(
    H.pluginCanOpenWeb({ kind: "provider", readonly: false, state: "connected", enabled: false, capabilities: { toggle: true }, web_url: url }),
    false,
    label + ": toggleable provider with enabled=false must hide open button"
  );
  assert.equal(
    H.pluginCanOpenWeb({ kind: "bridge", readonly: false, state: "disabled", enabled: true, capabilities: { toggle: true }, web_url: url }),
    false,
    label + ": toggleable bridge with state=disabled must hide open button"
  );

  // readonly non-service: state !== "disabled" && valid webHref
  assert.equal(
    H.pluginCanOpenWeb({ kind: "provider", readonly: true, state: "connected", enabled: true, capabilities: {}, web_url: url }),
    true,
    label + ": readonly connected provider must show open button"
  );
  assert.equal(
    H.pluginCanOpenWeb({ kind: "provider", readonly: true, state: "unconfigured", enabled: false, capabilities: {}, web_url: url }),
    true,
    label + ": readonly non-disabled provider must show open button"
  );
  assert.equal(
    H.pluginCanOpenWeb({ kind: "provider", readonly: true, state: "disabled", enabled: false, capabilities: {}, web_url: url }),
    false,
    label + ": readonly disabled provider must hide open button"
  );

  // 2. Card rendering in integrationsHTML
  const cardById = (html, id) => {
    const start = html.indexOf("data-plugin-card=\"" + id + "\"");
    assert.ok(start >= 0, label + ": missing card for " + id);
    const end = html.indexOf("</article>", start);
    return html.slice(start, end);
  };
  const plugins = [
    { id: "svc-stop", name: "Svc Stop", kind: "service", state: "disabled", enabled: false, web_url: "http://127.0.0.1:9001", capabilities: { start: true, stop: true, toggle: true } },
    { id: "svc-err", name: "Svc Err", kind: "service", state: "error", enabled: true, web_url: "http://127.0.0.1:9002", capabilities: { start: true, stop: true, toggle: true } },
    { id: "svc-conn", name: "Svc Conn", kind: "service", state: "connecting", enabled: true, web_url: "http://127.0.0.1:9003", capabilities: { start: true, stop: true, toggle: true } },
    { id: "svc-run", name: "Svc Run", kind: "service", state: "connected", enabled: true, web_url: "http://127.0.0.1:9004/app", capabilities: { start: true, stop: true, toggle: true } },
    { id: "prov-off", name: "Prov Off", kind: "provider", readonly: false, state: "disabled", enabled: false, web_url: "https://git.example.com/off", capabilities: { toggle: true } },
    { id: "prov-on", name: "Prov On", kind: "provider", readonly: false, state: "connected", enabled: true, web_url: "https://git.example.com/on", capabilities: { toggle: true } },
    { id: "ro-on", name: "RO On", kind: "provider", readonly: true, state: "connected", enabled: true, web_url: "https://ro.example.com/on", capabilities: {} },
    { id: "ro-off", name: "RO Off", kind: "provider", readonly: true, state: "disabled", enabled: false, web_url: "https://ro.example.com/off", capabilities: {} },
  ];
  const gridHtml = H.integrationsHTML({ integrations: [], notify: {} }, { plugins, errors: [] });
  for (const hiddenId of ["svc-stop", "svc-err", "svc-conn", "prov-off", "ro-off"]) {
    assert.ok(!cardById(gridHtml, hiddenId).includes("int-web-link"), label + ": card " + hiddenId + " must NOT render int-web-link");
  }
  for (const [shownId, wantHref] of [
    ["svc-run", "http://127.0.0.1:9004/app"],
    ["prov-on", "https://git.example.com/on"],
    ["ro-on", "https://ro.example.com/on"],
  ]) {
    const chunk = cardById(gridHtml, shownId);
    assert.ok(chunk.includes("int-web-link"), label + ": card " + shownId + " must render int-web-link");
    assert.ok(chunk.includes("href=\"" + wantHref + "\""), label + ": card " + shownId + " href mismatch");
  }

  // 3. Modal overview + live Start / Stop refresh (card & modal both update immediately)
  let serverSvc = {
    id: "live-svc", name: "Live Svc", kind: "service", version: "1.0.0",
    state: "disabled", enabled: false, web_url: "http://127.0.0.1:9123/ui",
    capabilities: { start: true, stop: true, restart: true, check: true, toggle: true },
  };
  let serverProv = {
    id: "live-prov", name: "Live Prov", kind: "provider", version: "1.0.0", readonly: false,
    state: "disabled", enabled: false, web_url: "https://prov.example.com/panel",
    capabilities: { check: true, toggle: true },
  };
  const intState = { integrations: [], notify: {} };
  H.setViewState("auto", "integrations", intState, { plugins: [structuredClone(serverSvc), structuredClone(serverProv)], errors: [] });

  let resolveAction = null;
  fetchHandler = async (reqUrl, opts = {}) => {
    const u = String(reqUrl);
    const body = opts.body ? JSON.parse(opts.body) : {};
    if (u.includes("/api/super/plugins/live-svc/action")) {
      return await new Promise((resolve) => {
        resolveAction = () => {
          if (body.action === "start") serverSvc = { ...serverSvc, state: "connected", enabled: true };
          else if (body.action === "stop") serverSvc = { ...serverSvc, state: "disabled", enabled: false };
          resolve({ ok: true, status: 200, headers: { get() { return ""; } }, json: async () => ({ ok: true, plugin: structuredClone(serverSvc) }) });
        };
      });
    }
    if (u.includes("/api/super/plugins/live-prov/action")) {
      if (body.action === "start") serverProv = { ...serverProv, state: "connected", enabled: true };
      else if (body.action === "stop") serverProv = { ...serverProv, state: "disabled", enabled: false };
      return { ok: true, status: 200, headers: { get() { return ""; } }, json: async () => ({ ok: true, plugin: structuredClone(serverProv) }) };
    }
    if (u.includes("/api/super/plugins")) {
      return { ok: true, status: 200, headers: { get() { return ""; } }, json: async () => ({ plugins: [structuredClone(serverSvc), structuredClone(serverProv)], errors: [] }) };
    }
    return { ok: true, status: 200, headers: { get() { return ""; } }, json: async () => ({ ok: true }) };
  };

  // Stopped service modal initially hides plg-web-btn
  H.openPluginModal("live-svc", "overview");
  const modalBody = getEl("#int-modal-body");
  const autoBody = getEl("#auto-body");
  assert.ok(!modalBody.innerHTML.includes("plg-web-btn"), label + ": stopped service modal must hide plg-web-btn");
  assert.ok(modalBody.innerHTML.includes("data-plg-act=\"start\""), label + ": stopped service modal must show start action");

  // Click Start -> stays hidden while busy -> appears in modal & card after action completes
  const startClick = modalBody.onclick({ target: { closest: () => ({ disabled: false, dataset: { plgAct: "start" }, hasAttribute: () => false }) } });
  assert.ok(!modalBody.innerHTML.includes("plg-web-btn"), label + ": plg-web-btn must remain hidden while starting");
  assert.ok(typeof resolveAction === "function", label + ": start request not dispatched");
  resolveAction();
  resolveAction = null;
  await startClick;
  assert.ok(modalBody.innerHTML.includes("plg-web-btn"), label + ": started service modal must immediately show plg-web-btn");
  assert.ok(modalBody.innerHTML.includes("href=\"http://127.0.0.1:9123/ui\""), label + ": started service modal href mismatch");
  assert.ok(cardById(autoBody.innerHTML, "live-svc").includes("int-web-link"), label + ": started service card must immediately show int-web-link");

  // Click Stop -> immediately hides while busy -> stays hidden in modal & card after action completes
  const stopClick = modalBody.onclick({ target: { closest: () => ({ disabled: false, dataset: { plgAct: "stop" }, hasAttribute: () => false }) } });
  assert.ok(!modalBody.innerHTML.includes("plg-web-btn"), label + ": plg-web-btn must hide while stopping");
  assert.ok(typeof resolveAction === "function", label + ": stop request not dispatched");
  resolveAction();
  resolveAction = null;
  await stopClick;
  assert.ok(!modalBody.innerHTML.includes("plg-web-btn"), label + ": stopped service modal must immediately hide plg-web-btn");
  assert.ok(!cardById(autoBody.innerHTML, "live-svc").includes("int-web-link"), label + ": stopped service card must immediately hide int-web-link");

  // Card toggle switch (togglePluginCard): starting hides while connecting then shows; stopping immediately hides
  const cardBtn = { disabled: false };
  const toggleOn = H.togglePluginCard("live-svc", cardBtn);
  assert.ok(!cardById(autoBody.innerHTML, "live-svc").includes("int-web-link"), label + ": card must keep int-web-link hidden while toggle-starting");
  assert.ok(typeof resolveAction === "function", label + ": card toggle start not dispatched");
  resolveAction();
  resolveAction = null;
  await toggleOn;
  assert.ok(cardById(autoBody.innerHTML, "live-svc").includes("int-web-link"), label + ": card must show int-web-link after toggle-start succeeds");
  const toggleOff = H.togglePluginCard("live-svc", cardBtn);
  assert.ok(!cardById(autoBody.innerHTML, "live-svc").includes("int-web-link"), label + ": card must immediately hide int-web-link while toggle-stopping");
  assert.ok(typeof resolveAction === "function", label + ": card toggle stop not dispatched");
  resolveAction();
  resolveAction = null;
  await toggleOff;
  assert.ok(!cardById(autoBody.innerHTML, "live-svc").includes("int-web-link"), label + ": card must keep int-web-link hidden after toggle-stop succeeds");

  // Non-service toggleable provider modal: disabled -> enable -> disable
  H.openPluginModal("live-prov", "overview");
  assert.ok(!modalBody.innerHTML.includes("plg-web-btn"), label + ": disabled provider modal must hide plg-web-btn");
  await modalBody.onclick({ target: { closest: () => ({ disabled: false, dataset: { plgAct: "start" }, hasAttribute: () => false }) } });
  assert.ok(modalBody.innerHTML.includes("plg-web-btn"), label + ": enabled provider modal must show plg-web-btn");
  assert.ok(cardById(autoBody.innerHTML, "live-prov").includes("int-web-link"), label + ": enabled provider card must show int-web-link");
  await modalBody.onclick({ target: { closest: () => ({ disabled: false, dataset: { plgAct: "stop" }, hasAttribute: () => false }) } });
  assert.ok(!modalBody.innerHTML.includes("plg-web-btn"), label + ": re-disabled provider modal must hide plg-web-btn");
  assert.ok(!cardById(autoBody.innerHTML, "live-prov").includes("int-web-link"), label + ": re-disabled provider card must hide int-web-link");

  // Readonly non-service plugin modal: connected shows plg-web-btn, disabled hides it
  const roOn = { id: "ro-modal-on", name: "RO Modal On", kind: "provider", readonly: true, state: "connected", enabled: true, web_url: "https://ro.example.com/ok", capabilities: {} };
  const roOff = { id: "ro-modal-off", name: "RO Modal Off", kind: "provider", readonly: true, state: "disabled", enabled: false, web_url: "https://ro.example.com/off", capabilities: {} };
  H.setViewState("auto", "integrations", intState, { plugins: [roOn, roOff], errors: [] });
  H.openPluginModal("ro-modal-on", "overview");
  assert.ok(modalBody.innerHTML.includes("plg-web-btn"), label + ": readonly connected provider modal must show plg-web-btn");
  H.openPluginModal("ro-modal-off", "overview");
  assert.ok(!modalBody.innerHTML.includes("plg-web-btn"), label + ": readonly disabled provider modal must hide plg-web-btn");

  console.log("PASS " + label);
}

(async () => {
  await runSuite("web/app.js", path.join("web", "app.js"));
  console.log("OK: plugin web open visibility VM tests passed");
})().catch((err) => {
  console.error(err && err.stack ? err.stack : err);
  process.exit(1);
});
`
	out, err := runNodeScript(t, jsTest, root)
	if err != nil {
		t.Fatalf("plugin web open visibility VM test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "OK: plugin web open visibility VM tests passed") {
		t.Fatalf("unexpected node output:\n%s", string(out))
	}
}

func TestLocalPluginUpdateAllMultiGitRepoDeduplicationAndSecurity(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)
	h := s.Routes()

	type fakeRepo struct {
		commit string
		branch string
		dir    string
		fail   string
	}
	packDir := t.TempDir()
	betaDir := t.TempDir()
	downDir := t.TempDir()

	writeManifest := func(dir, id, ver string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		mf := fmt.Sprintf(`{"schema_version":2,"id":%q,"name":%q,"description":"git fixture","kind":"service","version":%q}`, id, id, ver)
		if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(mf), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(packDir, "calico-plugins.json"), []byte(`{"plugins":["p1/plugin.json","p2/plugin.json"]}`), 0o600)
	writeManifest(filepath.Join(packDir, "p1"), "git-a1", "1.0.0")
	writeManifest(filepath.Join(packDir, "p2"), "git-a2", "2.0.0")
	writeManifest(betaDir, "git-b1", "1.0.0")
	if err := os.WriteFile(filepath.Join(betaDir, "README.md"), []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeManifest(downDir, "git-down", "1.0.0")

	packURL := "https://token_secret_abc@github.com/example/pack-alpha.git"
	betaURL := "git@github.com:example/plugin-beta.git"
	downURL := "https://github.com/example/down-repo.git"

	var mu sync.Mutex
	repos := map[string]*fakeRepo{
		packURL: {commit: "aaa1111", branch: "main", dir: packDir},
		betaURL: {commit: "bbb1111", branch: "main", dir: betaDir},
		downURL: {commit: "ddd1111", branch: "main", dir: downDir},
	}
	cloneCounts := map[string]int{}
	cloneMetaByDir := map[string]string{}

	s.sup.plugins.runGitFn = func(_ context.Context, cwd string, args ...string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if len(args) > 0 && args[0] == "clone" {
			if len(args) < 3 {
				return "", fmt.Errorf("bad clone args: %v", args)
			}
			srcURL := args[len(args)-2]
			dstDir := args[len(args)-1]
			cloneCounts[srcURL]++
			fr := repos[srcURL]
			if fr == nil {
				return "", fmt.Errorf("unknown fake repo %q", srcURL)
			}
			if fr.fail != "" {
				return "", fmt.Errorf("%s", fr.fail)
			}
			if err := copyPluginDirSafely(fr.dir, dstDir); err != nil {
				return "", err
			}
			cloneMetaByDir[dstDir] = srcURL
			return "", nil
		}
		if len(args) >= 2 && args[0] == "rev-parse" {
			srcURL := cloneMetaByDir[cwd]
			fr := repos[srcURL]
			if fr == nil {
				return "", fmt.Errorf("not a git repo")
			}
			if args[1] == "--short" {
				return fr.commit + "\n", nil
			}
			if args[1] == "--abbrev-ref" {
				return fr.branch + "\n", nil
			}
		}
		return "", fmt.Errorf("unsupported fake git command: %v", args)
	}

	// Install all 4 plugins from 3 distinct Git URLs.
	for _, src := range []string{packURL, betaURL, downURL} {
		pv, err := s.sup.plugins.PreviewInstall(context.Background(), src, "")
		if err != nil {
			t.Fatalf("PreviewInstall %s: %v", src, err)
		}
		if _, _, err := s.sup.plugins.ConfirmInstall(context.Background(), LocalPluginInstallRequest{
			PreviewToken: pv.PreviewToken,
		}); err != nil {
			t.Fatalf("ConfirmInstall %s: %v", src, err)
		}
	}

	// Verify .meta.json records generic multi-repo metadata & sanitized RepoURL.
	mA1 := readLocalPluginMeta(filepath.Join(calicoDir, "plugins", "git-a1"))
	if mA1.SourceType != "git_https" || mA1.RepoURL != "https://github.com/example/pack-alpha.git" || mA1.Subpath != "p1" || mA1.Ref != "main" || mA1.Commit != "aaa1111" {
		t.Fatalf("unexpected git-a1 meta: %+v", mA1)
	}
	mB1 := readLocalPluginMeta(filepath.Join(calicoDir, "plugins", "git-b1"))
	if mB1.SourceType != "git_ssh" || mB1.RepoURL != betaURL || mB1.Commit != "bbb1111" {
		t.Fatalf("unexpected git-b1 meta: %+v", mB1)
	}

	// Advance upstream repos:
	// - pack-alpha: bump both git-a1 (1.0.0 -> 1.3.0) and git-a2 (2.0.0 -> 2.1.0), new commit aaa2222
	// - plugin-beta: commit-only update (bbb1111 -> bbb2222, same version 1.0.0!)
	// - down-repo: simulate remote network outage
	mu.Lock()
	writeManifest(filepath.Join(packDir, "p1"), "git-a1", "1.3.0")
	writeManifest(filepath.Join(packDir, "p2"), "git-a2", "2.1.0")
	repos[packURL].commit = "aaa2222"
	if err := os.WriteFile(filepath.Join(betaDir, "README.md"), []byte("v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	repos[betaURL].commit = "bbb2222"
	repos[downURL].fail = "fatal: repository unreachable"
	cloneCounts = map[string]int{}
	mu.Unlock()

	// Step 1: dry-run batch update via HTTP API.
	dryRec := doPluginReq(t, h, "POST", "/api/super/plugins/update", map[string]any{"dry_run": true})
	if dryRec.Code != http.StatusOK {
		t.Fatalf("POST /api/super/plugins/update dry_run -> %d: %s", dryRec.Code, dryRec.Body.String())
	}
	if strings.Contains(dryRec.Body.String(), "token_secret_abc") {
		t.Fatalf("batch update preview leaked URL credentials:\n%s", dryRec.Body.String())
	}
	var dryResp LocalPluginBatchUpdateResponse
	if err := json.Unmarshal(dryRec.Body.Bytes(), &dryResp); err != nil {
		t.Fatalf("decode dryResp: %v", err)
	}
	if dryResp.PreviewToken == "" || dryResp.Summary.UpdateAvailable != 3 || dryResp.Summary.Failed != 1 {
		t.Fatalf("unexpected batch preview response: %+v", dryResp)
	}

	// Verify pack-alpha (2 plugins sharing same repo+ref) was cloned ONLY ONCE!
	mu.Lock()
	packClones := cloneCounts[packURL]
	betaClones := cloneCounts[betaURL]
	mu.Unlock()
	if packClones != 1 || betaClones != 1 {
		t.Fatalf("expected 1 clone per unique (source, ref), got pack=%d beta=%d", packClones, betaClones)
	}

	// Step 2: apply confirmed batch update via HTTP API (must NOT re-clone!).
	applyRec := doPluginReq(t, h, "POST", "/api/super/plugins/update", map[string]any{
		"preview_token": dryResp.PreviewToken,
	})
	if applyRec.Code != http.StatusOK {
		t.Fatalf("POST /api/super/plugins/update apply -> %d: %s", applyRec.Code, applyRec.Body.String())
	}
	if strings.Contains(applyRec.Body.String(), "token_secret_abc") {
		t.Fatalf("batch update apply leaked URL credentials:\n%s", applyRec.Body.String())
	}
	var applyResp LocalPluginBatchUpdateResponse
	if err := json.Unmarshal(applyRec.Body.Bytes(), &applyResp); err != nil {
		t.Fatalf("decode applyResp: %v", err)
	}
	if applyResp.Summary.Updated != 3 || applyResp.Summary.Failed != 1 {
		t.Fatalf("unexpected batch apply summary: %+v", applyResp.Summary)
	}
	mu.Lock()
	packClonesAfter := cloneCounts[packURL]
	mu.Unlock()
	if packClonesAfter != 1 {
		t.Fatalf("apply phase must reuse staged clone without re-cloning, got %d clones", packClonesAfter)
	}

	// Verify commit-only update landed on git-b1.
	mB1After := readLocalPluginMeta(filepath.Join(calicoDir, "plugins", "git-b1"))
	if mB1After.Commit != "bbb2222" {
		t.Fatalf("expected git-b1 commit bbb2222 after commit-only update, got %+v", mB1After)
	}

	// Replay of one-time batch preview_token must return 400 Bad Request.
	replayRec := doPluginReq(t, h, "POST", "/api/super/plugins/update", map[string]any{
		"preview_token": dryResp.PreviewToken,
	})
	if replayRec.Code != http.StatusBadRequest {
		t.Fatalf("replayed batch preview_token must return 400, got %d: %s", replayRec.Code, replayRec.Body.String())
	}
}

func TestIsWithinDirSymlinkedHomeMissingSubdir(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	realHome := filepath.Join(base, "real-home")
	realCalicoDir := filepath.Join(realHome, ".calico")
	realPluginDir := filepath.Join(realCalicoDir, "plugins", "myplugin")
	if err := os.MkdirAll(realPluginDir, 0o700); err != nil {
		t.Fatal(err)
	}
	existingReal := filepath.Join(realCalicoDir, "existing.json")
	if err := os.WriteFile(existingReal, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	homeLink := filepath.Join(base, "home-link")
	if err := os.Symlink(realHome, homeLink); err != nil {
		t.Fatal(err)
	}
	linkCalicoDir := filepath.Join(homeLink, ".calico")
	linkPluginDir := filepath.Join(linkCalicoDir, "plugins", "myplugin")

	// .calico/myplugin does not exist yet.
	missingCfg := filepath.Join(linkCalicoDir, "myplugin", "config.json")
	if !isWithinDir(missingCfg, realCalicoDir) {
		t.Fatalf("expected %q to be within real calicoDir %q", missingCfg, realCalicoDir)
	}
	if !isWithinDir(missingCfg, linkCalicoDir) {
		t.Fatalf("expected %q to be within symlinked calicoDir %q", missingCfg, linkCalicoDir)
	}
	if !isWithinDir(missingCfg, realHome) {
		t.Fatalf("expected %q to be within real home %q", missingCfg, realHome)
	}
	if !isWithinDir(missingCfg, homeLink) {
		t.Fatalf("expected %q to be within symlinked home %q", missingCfg, homeLink)
	}
	if isWithinDir(missingCfg, realPluginDir) {
		t.Fatalf("expected %q NOT to be within real plugin dir %q", missingCfg, realPluginDir)
	}
	if isWithinDir(missingCfg, linkPluginDir) {
		t.Fatalf("expected %q NOT to be within symlinked plugin dir %q", missingCfg, linkPluginDir)
	}

	// Two levels of missing subdirectories under symlinked home.
	deepMissing := filepath.Join(linkCalicoDir, "a", "b", "c.json")
	if !isWithinDir(deepMissing, realCalicoDir) || !isWithinDir(deepMissing, linkCalicoDir) {
		t.Fatalf("expected multi-level missing path %q to be within calicoDir", deepMissing)
	}
	if !isWithinDir(deepMissing, realHome) || !isWithinDir(deepMissing, homeLink) {
		t.Fatalf("expected multi-level missing path %q to be within home", deepMissing)
	}

	// Existing file accessed through symlinked home.
	existingViaLink := filepath.Join(linkCalicoDir, "existing.json")
	if !isWithinDir(existingViaLink, realCalicoDir) || !isWithinDir(existingViaLink, linkCalicoDir) {
		t.Fatalf("expected existing symlinked file %q to be within calicoDir", existingViaLink)
	}
	if !isWithinDir(existingViaLink, realHome) || !isWithinDir(existingViaLink, homeLink) {
		t.Fatalf("expected existing symlinked file %q to be within home", existingViaLink)
	}

	// canonicalPluginPath resolves missing nested paths consistently across symlinked and real prefixes.
	realMissingCfg := filepath.Join(realCalicoDir, "myplugin", "config.json")
	if gotLink, gotReal := canonicalPluginPath(missingCfg), canonicalPluginPath(realMissingCfg); gotLink != gotReal {
		t.Fatalf("canonicalPluginPath mismatch for missing subdir: link=%q real=%q", gotLink, gotReal)
	}
}

func TestIsWithinDirContainmentSecurity(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	root := filepath.Join(base, "root")
	innerDir := filepath.Join(root, "inner")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(innerDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	outsideExisting := filepath.Join(outside, "existing.txt")
	if err := os.WriteFile(outsideExisting, []byte("outside\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	escapeLink := filepath.Join(root, "escape-link")
	if err := os.Symlink(outside, escapeLink); err != nil {
		t.Fatal(err)
	}
	goodLink := filepath.Join(root, "good-link")
	if err := os.Symlink(innerDir, goodLink); err != nil {
		t.Fatal(err)
	}

	// Path traversal via .. must be rejected.
	if isWithinDir(filepath.Join(root, "..", "outside", "missing.json"), root) {
		t.Fatalf("expected ../ traversal to be rejected")
	}
	if isWithinDir(filepath.Join(root, "sub", "..", "..", "outside", "existing.txt"), root) {
		t.Fatalf("expected nested ../ traversal to be rejected")
	}
	if isWithinDir(root+"-sibling/file.json", root) {
		t.Fatalf("expected sibling prefix collision to be rejected")
	}

	// Absolute paths outside root must be rejected.
	if isWithinDir(filepath.Join(outside, "missing.json"), root) {
		t.Fatalf("expected outside missing absolute path to be rejected")
	}
	if isWithinDir(outsideExisting, root) {
		t.Fatalf("expected outside existing absolute path to be rejected")
	}

	// Symlink inside root pointing outside must be rejected whether target exists or not.
	if isWithinDir(filepath.Join(escapeLink, "missing.json"), root) {
		t.Fatalf("expected escape-link with missing tail file to be rejected")
	}
	if isWithinDir(filepath.Join(escapeLink, "deep", "missing.json"), root) {
		t.Fatalf("expected escape-link with nested missing tail file to be rejected")
	}
	if isWithinDir(filepath.Join(escapeLink, "existing.txt"), root) {
		t.Fatalf("expected escape-link with existing tail file to be rejected")
	}

	// Benign symlink pointing inside root with missing tail segments must be allowed.
	if !isWithinDir(filepath.Join(goodLink, "config.json"), root) {
		t.Fatalf("expected benign in-root symlink with missing file to be allowed")
	}
	if !isWithinDir(filepath.Join(goodLink, "nested", "config.json"), root) {
		t.Fatalf("expected benign in-root symlink with nested missing subdir to be allowed")
	}
}

func TestResolveConfigPathSymlinkedHomeFirstInstall(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	realHome := filepath.Join(base, "real-home")
	realCalicoDir := filepath.Join(realHome, ".calico")
	realPluginDir := filepath.Join(realCalicoDir, "plugins", "myplugin")
	if err := os.MkdirAll(realPluginDir, 0o700); err != nil {
		t.Fatal(err)
	}

	homeLink := filepath.Join(base, "home-link")
	if err := os.Symlink(realHome, homeLink); err != nil {
		t.Fatal(err)
	}
	linkCalicoDir := filepath.Join(homeLink, ".calico")

	mgr := newLocalPluginManager(linkCalicoDir, homeLink, nil, nil, nil)
	it := &discoveredLocalPlugin{
		id:          "myplugin",
		dir:         filepath.Join(linkCalicoDir, "plugins", "myplugin"),
		resolvedDir: realPluginDir,
		manifest: LocalPluginManifest{
			ID:         "myplugin",
			ConfigFile: "${CALICO_DIR}/myplugin/config.json",
			AgentFile:  "${CALICO_DIR}/myplugin/agent.json",
			Logs: &LocalPluginLogsSpec{
				Type: "file",
				Path: "${CALICO_DIR}/myplugin/logs/app.log",
			},
		},
	}

	// None of .calico/myplugin or .calico/myplugin/logs exist yet.
	cfgPath, err := mgr.resolveConfigPath(it)
	if err != nil {
		t.Fatalf("resolveConfigPath failed on symlinked home first install: %v", err)
	}
	wantCfgPath := filepath.Join(linkCalicoDir, "myplugin", "config.json")
	if cfgPath != wantCfgPath {
		t.Fatalf("resolveConfigPath = %q, want %q", cfgPath, wantCfgPath)
	}

	logPath, err := mgr.resolveLogFilePath(it.manifest.Logs.Path, it, cfgPath)
	if err != nil {
		t.Fatalf("resolveLogFilePath failed on symlinked home first install: %v", err)
	}
	wantLogPath := filepath.Join(linkCalicoDir, "myplugin", "logs", "app.log")
	if logPath != wantLogPath {
		t.Fatalf("resolveLogFilePath = %q, want %q", logPath, wantLogPath)
	}

	agentPath, err := mgr.resolveSubSpecPath(it.manifest.AgentFile, it.resolvedDir)
	if err != nil {
		t.Fatalf("resolveSubSpecPath failed on symlinked home first install: %v", err)
	}
	wantAgentPath := filepath.Join(linkCalicoDir, "myplugin", "agent.json")
	if agentPath != wantAgentPath {
		t.Fatalf("resolveSubSpecPath = %q, want %q", agentPath, wantAgentPath)
	}

	// Writing atomically to cfgPath creates the missing directory and lands in realHome.
	payload := []byte("{\"enabled\":true}\n")
	if err := writeFileAtomic0600(cfgPath, payload); err != nil {
		t.Fatalf("writeFileAtomic0600(%q): %v", cfgPath, err)
	}
	realCfgPath := filepath.Join(realCalicoDir, "myplugin", "config.json")
	got, err := os.ReadFile(realCfgPath)
	if err != nil {
		t.Fatalf("expected config written to real path %q: %v", realCfgPath, err)
	}
	if string(got) != string(payload) {
		t.Fatalf("written config mismatch: got %q, want %q", string(got), string(payload))
	}
	fi, err := os.Stat(realCfgPath)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("expected mode 0600 on %q, err=%v mode=%v", realCfgPath, err, fi)
	}
}

func TestCoerceStringListPreserveTrailingSpace(t *testing.T) {
	t.Parallel()

	t.Run("preserve_true_array_and_string_inputs", func(t *testing.T) {
		f := LocalPluginField{Key: "triggers", Label: "Triggers", Type: "string_list", PreserveTrailingSpace: true}

		gotAny, err := coerceSchemaValue(f, []any{"收到 ", "  收到 ", "收到", "   ", "\t  ", "ok  ", "tab\t", "keep \t"})
		if err != nil {
			t.Fatalf("[]any coerce failed: %v", err)
		}
		wantAny := []string{"收到 ", "收到", "ok  ", "tab", "keep "}
		if !reflect.DeepEqual(gotAny, wantAny) {
			t.Fatalf("[]any got %#v, want %#v", gotAny, wantAny)
		}

		gotStrSlice, err := coerceSchemaValue(f, []string{"  /ask ", "/ask ", "/ask", "   "})
		if err != nil {
			t.Fatalf("[]string coerce failed: %v", err)
		}
		wantStrSlice := []string{"/ask ", "/ask"}
		if !reflect.DeepEqual(gotStrSlice, wantStrSlice) {
			t.Fatalf("[]string got %#v, want %#v", gotStrSlice, wantStrSlice)
		}

		gotMultiline, err := coerceSchemaValue(f, "  收到 \n   \n\t\n/calico \n收到\n收到 ")
		if err != nil {
			t.Fatalf("multiline string coerce failed: %v", err)
		}
		wantMultiline := []string{"收到 ", "/calico ", "收到"}
		if !reflect.DeepEqual(gotMultiline, wantMultiline) {
			t.Fatalf("multiline got %#v, want %#v", gotMultiline, wantMultiline)
		}

		gotCRLF, err := coerceSchemaValue(f, "收到 \r\n  \r\n/c  \r\n")
		if err != nil {
			t.Fatalf("CRLF string coerce failed: %v", err)
		}
		wantCRLF := []string{"收到 ", "/c  "}
		if !reflect.DeepEqual(gotCRLF, wantCRLF) {
			t.Fatalf("CRLF got %#v, want %#v", gotCRLF, wantCRLF)
		}

		gotComma, err := coerceSchemaValue(f, "收到 , /calico , 收到")
		if err != nil {
			t.Fatalf("comma string coerce failed: %v", err)
		}
		wantComma := []string{"收到 ", "/calico ", "收到"}
		if !reflect.DeepEqual(gotComma, wantComma) {
			t.Fatalf("comma got %#v, want %#v", gotComma, wantComma)
		}

		gotBlankOnly, err := coerceSchemaValue(f, "  \n\t\n , ")
		if err != nil {
			t.Fatalf("blank-only optional field failed: %v", err)
		}
		if !reflect.DeepEqual(gotBlankOnly, []string{}) {
			t.Fatalf("blank-only got %#v, want empty slice", gotBlankOnly)
		}

		reqField := f
		reqField.Required = true
		if _, err := coerceSchemaValue(reqField, "  \n   \t "); err == nil || !strings.Contains(err.Error(), "requires at least one item") {
			t.Fatalf("expected required error for whitespace-only lines, got %v", err)
		}
		if _, err := coerceSchemaValue(reqField, []any{"   ", "\t"}); err == nil || !strings.Contains(err.Error(), "requires at least one item") {
			t.Fatalf("expected required error for whitespace-only array, got %v", err)
		}
	})

	t.Run("preserve_false_keeps_default_trim_behavior", func(t *testing.T) {
		f := LocalPluginField{Key: "prefixes", Label: "Prefixes", Type: "string_list"}

		gotAny, err := coerceSchemaValue(f, []any{"收到 ", "  收到  ", "收到", "   ", " /calico "})
		if err != nil {
			t.Fatalf("[]any coerce failed: %v", err)
		}
		want := []string{"收到", "/calico"}
		if !reflect.DeepEqual(gotAny, want) {
			t.Fatalf("default []any got %#v, want %#v", gotAny, want)
		}

		gotStrSlice, err := coerceSchemaValue(f, []string{" /c ", "/c", "  "})
		if err != nil {
			t.Fatalf("[]string coerce failed: %v", err)
		}
		if !reflect.DeepEqual(gotStrSlice, []string{"/c"}) {
			t.Fatalf("default []string got %#v, want [/c]", gotStrSlice)
		}

		gotMultiline, err := coerceSchemaValue(f, "  收到 \n   \n/calico , /calico ")
		if err != nil {
			t.Fatalf("default multiline coerce failed: %v", err)
		}
		if !reflect.DeepEqual(gotMultiline, want) {
			t.Fatalf("default multiline got %#v, want %#v", gotMultiline, want)
		}
	})

	t.Run("control_characters_rejected", func(t *testing.T) {
		for _, preserve := range []bool{false, true} {
			f := LocalPluginField{Key: "triggers", Label: "Triggers", Type: "string_list", PreserveTrailingSpace: preserve}
			badInputs := []struct {
				name string
				raw  any
			}{
				{"any_nul", []any{"收到\x00"}},
				{"any_mid_lf", []any{"foo\nbar"}},
				{"any_mid_cr", []any{"foo\rbar"}},
				{"slice_nul", []string{"收到\x00"}},
				{"string_nul", "收到 \nfoo\x00bar"},
				{"string_bare_cr", "收到 \rfoo"},
			}
			if preserve {
				badInputs = append(badInputs,
					struct {
						name string
						raw  any
					}{"any_trailing_lf", []any{"收到\n"}},
					struct {
						name string
						raw  any
					}{"any_trailing_cr", []any{"收到\r"}},
					struct {
						name string
						raw  any
					}{"any_leading_lf", []any{"\n收到 "}},
					struct {
						name string
						raw  any
					}{"slice_trailing_lf", []string{"收到\n"}},
				)
			}
			for _, tc := range badInputs {
				if _, err := coerceSchemaValue(f, tc.raw); err == nil || !strings.Contains(err.Error(), "control character") {
					t.Fatalf("preserve=%v %s: expected control character error, got %v", preserve, tc.name, err)
				}
			}
		}
	})
}

func TestLocalPluginConfigStringListTrailingSpaceRoundTrip(t *testing.T) {
	t.Parallel()
	s, _, calicoDir := newTestPluginServer(t)
	h := s.Routes()

	plugDir := filepath.Join(calicoDir, "plugins", "trigger-svc")
	if err := os.MkdirAll(plugDir, 0o700); err != nil {
		t.Fatal(err)
	}
	ctlPath := filepath.Join(plugDir, "ctl.sh")
	writeTestExecutable(t, ctlPath, "#!/bin/sh\necho '{\"state\":\"stopped\",\"summary\":\"idle\"}'\nexit 0\n")

	mf := `{
		"id": "trigger-svc",
		"name": "Trigger Service",
		"description": "Generic service plugin testing string_list trailing-space fidelity.",
		"kind": "service",
		"version": "1.0.0",
		"status_cmd": ["${PLUGIN_DIR}/ctl.sh"],
		"config_schema": [
			{ "key": "triggers", "label": "Triggers", "type": "string_list", "preserve_trailing_space": true, "required": true, "default": ["收到 "] },
			{ "key": "prefixes", "label": "Prefixes", "type": "string_list", "default": ["/c"] }
		]
	}`
	if err := os.WriteFile(filepath.Join(plugDir, "plugin.json"), []byte(mf), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1) Initial GET config exposes preserve_trailing_space on schema and keeps default trailing space.
	rec := doPluginReq(t, h, "GET", "/api/super/plugins/trigger-svc/config", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET config -> %d: %s", rec.Code, rec.Body.String())
	}
	var initResp LocalPluginConfigResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &initResp); err != nil {
		t.Fatalf("unmarshal GET config: %v", err)
	}
	if len(initResp.Schema) != 2 || !initResp.Schema[0].PreserveTrailingSpace || initResp.Schema[1].PreserveTrailingSpace {
		t.Fatalf("unexpected schema preserve_trailing_space flags: %+v", initResp.Schema)
	}
	if !reflect.DeepEqual(initResp.Values["triggers"], []any{"收到 "}) {
		t.Fatalf("initial default triggers lost trailing space: %#v", initResp.Values["triggers"])
	}

	// 2) POST array values: preserve_trailing_space=true preserves trailing spaces & exact dedup; default trims.
	rec = doPluginReq(t, h, "POST", "/api/super/plugins/trigger-svc/config", map[string]any{
		"values": map[string]any{
			"triggers": []string{"  收到 ", "收到", "收到 ", "   ", "/ask  "},
			"prefixes": []string{"  /calico ", "/c ", "/c"},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST config (array) -> %d: %s", rec.Code, rec.Body.String())
	}
	var saveResp struct {
		OK     bool               `json:"ok"`
		Schema []LocalPluginField `json:"schema"`
		Values map[string]any     `json:"values"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &saveResp); err != nil {
		t.Fatalf("unmarshal POST config: %v", err)
	}
	wantTriggers := []any{"收到 ", "收到", "/ask  "}
	wantPrefixes := []any{"/calico", "/c"}
	if !reflect.DeepEqual(saveResp.Values["triggers"], wantTriggers) {
		t.Fatalf("POST response triggers = %#v, want %#v", saveResp.Values["triggers"], wantTriggers)
	}
	if !reflect.DeepEqual(saveResp.Values["prefixes"], wantPrefixes) {
		t.Fatalf("POST response prefixes = %#v, want %#v", saveResp.Values["prefixes"], wantPrefixes)
	}

	// Verify on-disk config.json preserves trailing spaces verbatim.
	rawDisk, err := os.ReadFile(filepath.Join(plugDir, "config.json"))
	if err != nil {
		t.Fatalf("read config.json: %v", err)
	}
	var diskMap map[string]any
	if err := json.Unmarshal(rawDisk, &diskMap); err != nil {
		t.Fatalf("unmarshal config.json: %v", err)
	}
	if !reflect.DeepEqual(diskMap["triggers"], wantTriggers) {
		t.Fatalf("config.json triggers = %#v, want %#v", diskMap["triggers"], wantTriggers)
	}

	// Subsequent GET config returns exact trailing spaces without loss.
	rec = doPluginReq(t, h, "GET", "/api/super/plugins/trigger-svc/config", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET config after save -> %d: %s", rec.Code, rec.Body.String())
	}
	var afterResp LocalPluginConfigResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &afterResp); err != nil {
		t.Fatalf("unmarshal GET config after save: %v", err)
	}
	if !reflect.DeepEqual(afterResp.Values["triggers"], wantTriggers) {
		t.Fatalf("round-trip GET triggers = %#v, want %#v", afterResp.Values["triggers"], wantTriggers)
	}
	if !reflect.DeepEqual(afterResp.Values["prefixes"], wantPrefixes) {
		t.Fatalf("round-trip GET prefixes = %#v, want %#v", afterResp.Values["prefixes"], wantPrefixes)
	}

	// 3) POST multiline string input preserves trailing spaces and filters blank lines.
	rec = doPluginReq(t, h, "POST", "/api/super/plugins/trigger-svc/config", map[string]any{
		"values": map[string]any{
			"triggers": "  收到 \n   \n/go \n收到 ",
			"prefixes": " /c \n  /calico  ",
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST config (multiline) -> %d: %s", rec.Code, rec.Body.String())
	}
	var multiResp struct {
		Values map[string]any `json:"values"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &multiResp); err != nil {
		t.Fatalf("unmarshal multiline POST: %v", err)
	}
	if !reflect.DeepEqual(multiResp.Values["triggers"], []any{"收到 ", "/go "}) {
		t.Fatalf("multiline triggers = %#v, want [\"收到 \", \"/go \"]", multiResp.Values["triggers"])
	}
	if !reflect.DeepEqual(multiResp.Values["prefixes"], []any{"/c", "/calico"}) {
		t.Fatalf("multiline prefixes = %#v, want [\"/c\", \"/calico\"]", multiResp.Values["prefixes"])
	}

	// 4) POST control characters returns 400 Bad Request.
	for _, bad := range []any{[]string{"收到\n"}, []string{"收到\x00"}, "收到 \x00/go"} {
		rec = doPluginReq(t, h, "POST", "/api/super/plugins/trigger-svc/config", map[string]any{
			"values": map[string]any{"triggers": bad},
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("bad triggers %#v: expected 400, got %d (%s)", bad, rec.Code, rec.Body.String())
		}
	}
}
