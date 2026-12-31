package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bibibox/calico/internal/gitforge"
)

func newTestPluginCLIRunner(t *testing.T, s *Server, home, calicoDir, cwd string) (*pluginCLIRunner, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	ts := httptest.NewServer(s.Routes())
	t.Cleanup(ts.Close)

	out := &bytes.Buffer{}
	errOut := &bytes.Buffer{}
	r := &pluginCLIRunner{
		callAPI: func(method, path string, body any, timeout time.Duration) ([]byte, error) {
			var rd io.Reader
			if body != nil {
				b, err := json.Marshal(body)
				if err != nil {
					return nil, err
				}
				rd = bytes.NewReader(b)
			}
			req, err := http.NewRequest(method, ts.URL+path, rd)
			if err != nil {
				return nil, err
			}
			req.Header.Set("Authorization", "Bearer test-token")
			if body != nil {
				req.Header.Set("Content-Type", "application/json")
			}
			if timeout <= 0 {
				timeout = 30 * time.Second
			}
			resp, err := (&http.Client{Timeout: timeout}).Do(req)
			if err != nil {
				return nil, err
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			if resp.StatusCode >= 300 {
				var e struct{ Error string }
				if json.Unmarshal(raw, &e) == nil && e.Error != "" {
					return nil, fmt.Errorf("%s", e.Error)
				}
				return nil, fmt.Errorf("%s", strings.TrimSpace(string(raw)))
			}
			return raw, nil
		},
		in:        strings.NewReader(""),
		out:       out,
		errOut:    errOut,
		calicoDir: calicoDir,
		home:      home,
		cwd:       cwd,
	}
	return r, out, errOut
}

func TestPluginCLICommandParsingAndRegistration(t *testing.T) {
	t.Parallel()
	if cliCommands["plugin"] == nil {
		t.Fatalf("expected 'plugin' command registered in cliCommands")
	}

	s, home, calicoDir := newTestPluginServer(t)
	r, out, _ := newTestPluginCLIRunner(t, s, home, calicoDir, home)

	// Help output
	if err := r.run([]string{"--help"}); err != nil {
		t.Fatalf("plugin --help failed: %v", err)
	}
	for _, want := range []string{"ls", "info", "add", "start", "stop", "restart", "enable", "disable", "update", "remove", "doctor", "validate"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("help text missing %q:\n%s", want, out.String())
		}
	}

	// Usage / bad args errors
	badInvocations := [][]string{
		{},
		{"unknown-subcmd"},
		{"ls", "extra"},
		{"info"},
		{"add"},
		{"start"},
		{"stop"},
		{"restart"},
		{"enable"},
		{"disable"},
		{"update"},
		{"remove"},
		{"logs"},
		{"doctor", "a", "b"},
		{"validate", "a", "b"},
	}
	for _, args := range badInvocations {
		if err := r.run(args); err == nil {
			t.Fatalf("expected error for args %v, got nil", args)
		}
	}
}

func TestPluginSubprocessEnvIsolation(t *testing.T) {
	// 1) Pure unit tests on sanitizePluginBaseEnv and stripCalicoSecretEnv.
	sampleBase := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/tmp/home",
		"LANG=en_US.UTF-8",
		"CALICO_TOKEN=master_hub_token_secret",
		"CALICO_AUTH_TOKEN=auth_secret_123",
		"CALICO_WEBHOOK_SECRET=wh_secret_456",
		"CALICO_PEER_TOKEN=peer_secret_789",
		"CALICO_URL=http://127.0.0.1:7788",
		"CALICO_ADDR=:7788",
		"CALICO_HOME=/tmp/calico-home",
		"HERDR_SOCKET_PATH=/tmp/herdr.sock",
		"HERDR_PANE_ID=pane-router-1",
		"HERDR_TOKEN=herdr_secret",
		"CUSTOM_SAFE_VAR=keep_me",
	}
	sanitized := sanitizePluginBaseEnv(sampleBase)
	joined := "\n" + strings.Join(sanitized, "\n") + "\n"
	for _, mustStrip := range []string{
		"CALICO_TOKEN=",
		"CALICO_AUTH_TOKEN=",
		"CALICO_WEBHOOK_SECRET=",
		"CALICO_PEER_TOKEN=",
		"CALICO_URL=",
		"CALICO_ADDR=",
		"CALICO_HOME=",
		"HERDR_SOCKET_PATH=",
		"HERDR_PANE_ID=",
		"HERDR_TOKEN=",
	} {
		if strings.Contains(joined, "\n"+mustStrip) {
			t.Fatalf("sanitizePluginBaseEnv leaked %q in:\n%s", mustStrip, joined)
		}
	}
	for _, mustKeep := range []string{"PATH=/usr/bin:/bin", "HOME=/tmp/home", "LANG=en_US.UTF-8", "CUSTOM_SAFE_VAR=keep_me"} {
		if !strings.Contains(joined, "\n"+mustKeep+"\n") {
			t.Fatalf("sanitizePluginBaseEnv dropped %q from:\n%s", mustKeep, joined)
		}
	}

	strippedBridge := stripCalicoSecretEnv(sampleBase)
	joinedBridge := "\n" + strings.Join(strippedBridge, "\n") + "\n"
	for _, mustStrip := range []string{"CALICO_TOKEN=", "CALICO_AUTH_TOKEN=", "CALICO_WEBHOOK_SECRET=", "CALICO_PEER_TOKEN=", "CALICO_URL=", "CALICO_ADDR="} {
		if strings.Contains(joinedBridge, "\n"+mustStrip) {
			t.Fatalf("stripCalicoSecretEnv leaked %q in:\n%s", mustStrip, joinedBridge)
		}
	}
	for _, mustKeep := range []string{"CALICO_HOME=/tmp/calico-home", "HERDR_PANE_ID=pane-router-1", "PATH=/usr/bin:/bin"} {
		if !strings.Contains(joinedBridge, "\n"+mustKeep+"\n") {
			t.Fatalf("stripCalicoSecretEnv dropped %q from:\n%s", mustKeep, joinedBridge)
		}
	}

	// 2) End-to-end subprocess check through runPluginCmd & CLIProvider.runCmdWithInput.
	t.Setenv("CALICO_TOKEN", "hub_master_secret_should_not_leak")
	t.Setenv("CALICO_AUTH_TOKEN", "hub_auth_secret_should_not_leak")
	t.Setenv("CALICO_URL", "http://127.0.0.1:7788")
	t.Setenv("HERDR_SOCKET_PATH", "/tmp/secret-herdr.sock")
	t.Setenv("HERDR_PANE_ID", "router-pane-99")

	s, _, calicoDir := newTestPluginServer(t)
	if err := s.sup.secrets.Update("plugin:iso-svc", map[string]string{"own_secret": "iso_own_secret_value_111"}); err != nil {
		t.Fatal(err)
	}
	if err := s.sup.secrets.Update("plugin:other-svc", map[string]string{"other_secret": "other_plugin_secret_222"}); err != nil {
		t.Fatal(err)
	}

	plugDir := filepath.Join(calicoDir, "plugins", "iso-svc")
	envDump := filepath.Join(plugDir, "env.dump")
	ctlPath := filepath.Join(plugDir, "ctl.sh")
	writeTestExecutable(t, ctlPath, "#!/bin/sh\nenv > \""+envDump+"\"\nexit 0\n")
	mf := `{
		"schema_version": 2,
		"id": "iso-svc",
		"name": "Isolated Service",
		"description": "Verifies Hub sensitive env stripping.",
		"kind": "service",
		"version": "1.0.0",
		"start_cmd": ["${PLUGIN_DIR}/ctl.sh"],
		"status_cmd": ["${PLUGIN_DIR}/ctl.sh"],
		"config_schema": [
			{"key": "own_secret", "label": "Own Secret", "type": "secret", "env": "ISO_OWN_SECRET"}
		]
	}`
	if err := os.WriteFile(filepath.Join(plugDir, "plugin.json"), []byte(mf), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, _, err := s.sup.plugins.Action(context.Background(), "iso-svc", "start"); err != nil {
		t.Fatalf("start iso-svc: %v", err)
	}
	rawEnv, err := os.ReadFile(envDump)
	if err != nil {
		t.Fatalf("read env dump: %v", err)
	}
	envText := "\n" + string(rawEnv) + "\n"
	for _, leaked := range []string{
		"CALICO_TOKEN=",
		"hub_master_secret_should_not_leak",
		"CALICO_AUTH_TOKEN=",
		"hub_auth_secret_should_not_leak",
		"CALICO_URL=",
		"HERDR_SOCKET_PATH=",
		"HERDR_PANE_ID=",
		"other_plugin_secret_222",
	} {
		if strings.Contains(envText, leaked) {
			t.Fatalf("runPluginCmd leaked %q into subprocess env:\n%s", leaked, envText)
		}
	}
	for _, expected := range []string{
		"\nISO_OWN_SECRET=iso_own_secret_value_111\n",
		"\nCALICO_PLUGIN_ID=iso-svc\n",
		"\nCALICO_PLUGIN_DIR=",
		"\nCALICO_CONFIG_FILE=",
		"\nCALICO_DIR=",
		"\nPATH=",
	} {
		if !strings.Contains(envText, expected) {
			t.Fatalf("runPluginCmd missing expected %q in subprocess env:\n%s", expected, envText)
		}
	}

	// Also verify CLIProvider.runCmdWithInput strips CALICO_TOKEN & HERDR_SOCKET_PATH.
	prov, err := gitforge.NewCLIProvider(gitforge.CLIProviderSpec{
		Kind:    "env-check-prov",
		Name:    "Env Check Provider",
		Probe:   gitforge.CLIProbeSpec{Cmd: []string{"sh", "-c", "env"}},
		PollCmd: []string{"echo", "[]"},
	}, "", thisComputer)
	if err != nil {
		t.Fatalf("NewCLIProvider: %v", err)
	}
	provOut, err := prov.Run(context.Background(), []string{"sh", "-c", "env"}, nil)
	if err != nil {
		t.Fatalf("CLIProvider runCmdWithInput: %v", err)
	}
	if strings.Contains(string(provOut), "CALICO_TOKEN=") || strings.Contains(string(provOut), "HERDR_SOCKET_PATH=") {
		t.Fatalf("CLIProvider leaked Hub env vars:\n%s", string(provOut))
	}
}

func TestPluginUpgradeDiffDetection(t *testing.T) {
	t.Parallel()
	mgr := newLocalPluginManager(t.TempDir(), t.TempDir(), nil, nil, nil)

	base := LocalPluginManifest{
		SchemaVersion: 2,
		ID:            "diff-demo",
		Name:          "Diff Demo",
		Description:   "Base version",
		Kind:          "service",
		Version:       "1.0.0",
		StatusCmd:     []string{"${PLUGIN_DIR}/ctl.sh", "status"},
		StartCmd:      []string{"${PLUGIN_DIR}/ctl.sh", "start"},
		StopCmd:       []string{"${PLUGIN_DIR}/ctl.sh", "stop"},
		Permissions: &LocalPluginPermissions{
			Access:            "read_only",
			HubScopes:         []string{"channel:reply"},
			Network:           []string{"api.example.com"},
			WriteConfirmation: "owner_only",
		},
	}

	// 1) Identical manifest -> no diff
	same := base
	dSame := mgr.computePluginManifestDiff(&base, &same)
	if dSame.HasChanges || dSame.RequiresConfirmation || len(dSame.Changes) != 0 {
		t.Fatalf("expected no changes for identical manifest, got %+v", dSame)
	}

	// 2) Safe downgrade (remove stop_cmd, narrow access to read_only) -> HasChanges=true, RequiresConfirmation=false
	safer := base
	safer.StopCmd = nil
	safer.Permissions = &LocalPluginPermissions{
		Access:            "read_only",
		HubScopes:         []string{"channel:reply"},
		Network:           []string{"api.example.com"},
		WriteConfirmation: "always",
	}
	dSafer := mgr.computePluginManifestDiff(&base, &safer)
	if !dSafer.HasChanges || dSafer.RequiresConfirmation {
		t.Fatalf("expected HasChanges=true RequiresConfirmation=false for non-escalating diff, got %+v", dSafer)
	}

	// 3) Escalating changes: new install_cmd, modified start_cmd, read_only->read_write, new hub_scope, new network domain, relaxed write_confirmation
	risky := base
	risky.InstallCmd = []string{"${PLUGIN_DIR}/install.sh"}
	risky.StartCmd = []string{"${PLUGIN_DIR}/ctl.sh", "start", "--privileged"}
	risky.Permissions = &LocalPluginPermissions{
		Access:            "read_write",
		HubScopes:         []string{"channel:reply", "channel:human"},
		Network:           []string{"api.example.com", "evil.example.net"},
		WriteConfirmation: "none",
	}
	dRisky := mgr.computePluginManifestDiff(&base, &risky)
	if !dRisky.HasChanges || !dRisky.RequiresConfirmation {
		t.Fatalf("expected HasChanges=true & RequiresConfirmation=true, got %+v", dRisky)
	}
	gotFields := map[string]string{}
	for _, ch := range dRisky.Changes {
		gotFields[ch.Field] = ch.Category
	}
	for field, wantCat := range map[string]string{
		"install_cmd":                    "command_added",
		"start_cmd":                      "command_changed",
		"permissions.access":             "permission_escalated",
		"permissions.hub_scopes":         "permission_escalated",
		"permissions.network":            "permission_escalated",
		"permissions.write_confirmation": "permission_escalated",
	} {
		if gotFields[field] != wantCat {
			t.Fatalf("diff field %q: got category %q, want %q (all changes: %+v)", field, gotFields[field], wantCat, dRisky.Changes)
		}
	}
}

func TestPluginManifestV2ValidateAndDoctor(t *testing.T) {
	// Uses injectable version/bin probe overrides, so keep serial.
	origVer := pluginCurrentVersionFn
	origOS := pluginCurrentOSFn
	origLook := pluginLookPathFn
	origProbe := pluginProbeBinVersionFn
	t.Cleanup(func() {
		pluginCurrentVersionFn = origVer
		pluginCurrentOSFn = origOS
		pluginLookPathFn = origLook
		pluginProbeBinVersionFn = origProbe
	})

	pluginCurrentVersionFn = func() string { return "v0.3.6" }
	pluginCurrentOSFn = func() string { return runtime.GOOS }
	pluginLookPathFn = resolvePluginCommand
	pluginProbeBinVersionFn = func(binPath string) string {
		if strings.HasSuffix(binPath, "/sh") || filepath.Base(binPath) == "sh" {
			return "3.11.4"
		}
		return ""
	}

	// 1) Manifest validation accepts valid v2 fields and rejects malformed v2 fields.
	validV2 := LocalPluginManifest{
		SchemaVersion:    2,
		ID:               "v2-demo",
		Name:             "V2 Demo",
		Description:      "Manifest v2 validation test.",
		Kind:             "service",
		Version:          "1.0.0",
		MinCalicoVersion: "0.3.5",
		Author:           "community-dev",
		License:          "MIT",
		Repository:       "https://github.com/example/calico-plugin-demo",
		Keywords:         []string{"demo", "v2"},
		Requires: &LocalPluginRequires{
			OS:          []string{"linux", "darwin"},
			Bins:        []string{"sh"},
			MinVersions: map[string]string{"sh": "3.10"},
		},
		Permissions: &LocalPluginPermissions{
			Access:            "read_only",
			HubScopes:         []string{"channel:reply"},
			Network:           []string{"api.example.com"},
			WriteConfirmation: "owner_only",
		},
		DoctorCmd: []string{"${PLUGIN_DIR}/doctor.sh"},
	}
	if err := validateLocalPluginManifest(&validV2, "v2-demo"); err != nil {
		t.Fatalf("valid v2 manifest rejected: %v", err)
	}

	badCases := []struct {
		name string
		mod  func(*LocalPluginManifest)
		want string
	}{
		{"unsupported schema_version", func(m *LocalPluginManifest) { m.SchemaVersion = 9 }, "unsupported schema_version"},
		{"negative schema_version", func(m *LocalPluginManifest) { m.SchemaVersion = -1 }, "unsupported schema_version"},
		{"bad min_calico_version", func(m *LocalPluginManifest) { m.MinCalicoVersion = "next" }, "min_calico_version"},
		{"insecure repository", func(m *LocalPluginManifest) { m.Repository = "http://example.com/a" }, "repository"},
		{"bad requires os", func(m *LocalPluginManifest) { m.Requires = &LocalPluginRequires{OS: []string{"plan9"}} }, "requires.os"},
		{"shell metachar in requires bin", func(m *LocalPluginManifest) { m.Requires = &LocalPluginRequires{Bins: []string{"sh;evil"}} }, "requires.bins"},
		{"bad min_version value", func(m *LocalPluginManifest) {
			m.Requires = &LocalPluginRequires{MinVersions: map[string]string{"sh": "latest"}}
		}, "requires.min_versions"},
		{"bad permissions access", func(m *LocalPluginManifest) { m.Permissions = &LocalPluginPermissions{Access: "root"} }, "permissions.access"},
		{"bad hub_scope", func(m *LocalPluginManifest) {
			m.Permissions = &LocalPluginPermissions{HubScopes: []string{"BAD SCOPE"}}
		}, "permissions.hub_scopes"},
		{"bad write_confirmation", func(m *LocalPluginManifest) { m.Permissions = &LocalPluginPermissions{WriteConfirmation: "maybe"} }, "permissions.write_confirmation"},
		{"bad doctor_cmd", func(m *LocalPluginManifest) { m.DoctorCmd = []string{"sh -c bad"} }, "doctor_cmd"},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			cp := validV2
			tc.mod(&cp)
			err := validateLocalPluginManifest(&cp, "")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected error containing %q, got %v", tc.want, err)
			}
		})
	}

	// 2) ValidatePluginDir: valid v2 dir + unknown field warn vs --strict fail + missing bin fail + min_calico_version fail.
	s, home, calicoDir := newTestPluginServer(t)
	r, out, _ := newTestPluginCLIRunner(t, s, home, calicoDir, home)

	plugDir := filepath.Join(home, "dev-v2")
	writeTestExecutable(t, filepath.Join(plugDir, "ctl.sh"), "#!/bin/sh\necho ok\n")
	writeJSON := func(dir, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Valid v2 with an unknown future field: default validate passes (with warning), --strict fails.
	writeJSON(plugDir, `{
		"schema_version": 2,
		"id": "dev-v2",
		"name": "Dev V2",
		"description": "Valid v2 plugin with forward-compat unknown field.",
		"kind": "service",
		"version": "1.0.0",
		"min_calico_version": "0.3.5",
		"requires": {"os": ["`+runtime.GOOS+`"], "bins": ["sh"], "min_versions": {"sh": "3.10"}},
		"permissions": {"access": "read_only", "network": ["api.example.com"]},
		"status_cmd": ["${PLUGIN_DIR}/ctl.sh"],
		"future_extension_field": true
	}`)

	out.Reset()
	if err := r.run([]string{"validate", plugDir}); err != nil {
		t.Fatalf("validate (non-strict) should pass with unknown field warning, got err=%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "future_extension_field") {
		t.Fatalf("expected unknown field warning in validate output:\n%s", out.String())
	}

	out.Reset()
	if err := r.run([]string{"validate", "--strict", plugDir}); err == nil {
		t.Fatalf("validate --strict must fail on unknown field, got output:\n%s", out.String())
	}

	// Missing prerequisite binary fails validate.
	writeJSON(plugDir, `{
		"schema_version": 2,
		"id": "dev-v2",
		"name": "Dev V2",
		"description": "Missing prerequisite binary.",
		"kind": "service",
		"version": "1.0.0",
		"requires": {"bins": ["definitely_missing_binary_for_calico_test_999"]},
		"permissions": {"access": "read_only"}
	}`)
	out.Reset()
	if err := r.run([]string{"validate", plugDir}); err == nil {
		t.Fatalf("validate must fail when requires.bins is missing, output:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "definitely_missing_binary_for_calico_test_999") {
		t.Fatalf("expected missing binary name in validate output:\n%s", out.String())
	}

	// min_calico_version higher than current Calico version fails validate.
	writeJSON(plugDir, `{
		"schema_version": 2,
		"id": "dev-v2",
		"name": "Dev V2",
		"description": "Requires newer calico.",
		"kind": "service",
		"version": "1.0.0",
		"min_calico_version": "0.9.0",
		"permissions": {"access": "read_only"}
	}`)
	out.Reset()
	if err := r.run([]string{"validate", plugDir}); err == nil {
		t.Fatalf("validate must fail when min_calico_version > current calico version")
	}
	if !strings.Contains(out.String(), "requires calico >= 0.9.0") {
		t.Fatalf("expected min_calico_version failure message, got:\n%s", out.String())
	}

	// requires.min_versions higher than probed version fails validate.
	writeJSON(plugDir, `{
		"schema_version": 2,
		"id": "dev-v2",
		"name": "Dev V2",
		"description": "Requires newer sh.",
		"kind": "service",
		"version": "1.0.0",
		"requires": {"bins": ["sh"], "min_versions": {"sh": "4.0"}},
		"permissions": {"access": "read_only"}
	}`)
	out.Reset()
	if err := r.run([]string{"validate", plugDir}); err == nil {
		t.Fatalf("validate must fail when bin version < requires.min_versions")
	}
	if !strings.Contains(out.String(), "3.11.4 < required 4.0") {
		t.Fatalf("expected min_versions failure message, got:\n%s", out.String())
	}

	// 3) Doctor catches missing requires.bins and failing doctor_cmd via Hub API.
	instDir := filepath.Join(calicoDir, "plugins", "bad-doc")
	writeTestExecutable(t, filepath.Join(instDir, "ctl.sh"), "#!/bin/sh\necho '{\"state\":\"running\",\"summary\":\"up\"}'\nexit 0\n")
	writeTestExecutable(t, filepath.Join(instDir, "doc.sh"), "#!/bin/sh\necho 'missing oauth token' >&2\nexit 1\n")
	writeJSON(instDir, `{
		"schema_version": 2,
		"id": "bad-doc",
		"name": "Bad Doctor",
		"description": "Installed plugin with missing bin and failing doctor_cmd.",
		"kind": "service",
		"version": "1.0.0",
		"min_calico_version": "0.3.5",
		"requires": {"bins": ["definitely_missing_binary_for_calico_test_999"]},
		"permissions": {"access": "read_only"},
		"status_cmd": ["${PLUGIN_DIR}/ctl.sh"],
		"doctor_cmd": ["${PLUGIN_DIR}/doc.sh"]
	}`)

	out.Reset()
	err := r.run([]string{"doctor", "bad-doc"})
	if err == nil {
		t.Fatalf("doctor must return error for unhealthy plugin, output:\n%s", out.String())
	}
	for _, want := range []string{"definitely_missing_binary_for_calico_test_999", "doctor_cmd", "missing oauth token"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("doctor output missing %q:\n%s", want, out.String())
		}
	}
}

func TestPluginCLIEndToEndLifecycleAndConfirmations(t *testing.T) {
	t.Parallel()
	s, home, calicoDir := newTestPluginServer(t)

	// Prepare a local source directory for a v2 service plugin.
	srcParent := t.TempDir()
	srcDir := filepath.Join(srcParent, "my-svc")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ctlScript := `#!/bin/sh
STATE_FILE="${CALICO_PLUGIN_DIR}/running.state"
LOG_FILE="${CALICO_PLUGIN_DIR}/svc.log"
case "$1" in
  status)
    if [ -f "$STATE_FILE" ]; then
      printf '{"state":"running","summary":"PID 1234 · ok","pid":1234,"uptime_sec":120}\n'
      exit 0
    fi
    printf '{"state":"stopped","summary":"stopped"}\n'
    exit 3
    ;;
  start)
    echo "on" > "$STATE_FILE"
    echo "INFO started ok" >> "$LOG_FILE"
    echo "started"
    exit 0
    ;;
  stop)
    rm -f "$STATE_FILE"
    echo "INFO stopped ok" >> "$LOG_FILE"
    echo "stopped"
    exit 0
    ;;
  doctor)
    echo "all self-checks passed"
    exit 0
    ;;
  install)
    echo "installed" > "${CALICO_PLUGIN_DIR}/install.flag"
    echo "install hook ran"
    exit 0
    ;;
esac
exit 1
`
	writeTestExecutable(t, filepath.Join(srcDir, "ctl.sh"), ctlScript)
	v1Manifest := `{
		"schema_version": 2,
		"id": "cli-svc",
		"name": "CLI Demo Service",
		"description": "End-to-end CLI lifecycle test plugin.",
		"kind": "service",
		"version": "1.0.0",
		"author": "tester",
		"license": "MIT",
		"requires": {"os": ["` + runtime.GOOS + `"], "bins": ["sh"]},
		"permissions": {
			"access": "read_only",
			"network": ["api.example.com"],
			"write_confirmation": "owner_only"
		},
		"status_cmd": ["${PLUGIN_DIR}/ctl.sh", "status"],
		"start_cmd": ["${PLUGIN_DIR}/ctl.sh", "start"],
		"stop_cmd": ["${PLUGIN_DIR}/ctl.sh", "stop"],
		"doctor_cmd": ["${PLUGIN_DIR}/ctl.sh", "doctor"],
		"logs": {"type": "file", "path": "${PLUGIN_DIR}/svc.log", "tail_lines": 50}
	}`
	if err := os.WriteFile(filepath.Join(srcDir, "plugin.json"), []byte(v1Manifest), 0o600); err != nil {
		t.Fatal(err)
	}

	r, out, _ := newTestPluginCLIRunner(t, s, home, calicoDir, srcParent)

	// 1) Empty list
	if err := r.run([]string{"ls"}); err != nil {
		t.Fatalf("ls empty: %v", err)
	}
	if !strings.Contains(out.String(), "No plugins installed") {
		t.Fatalf("expected empty list hint, got:\n%s", out.String())
	}

	// 2) `add ./my-svc` declined via interactive "n" must NOT install!
	out.Reset()
	r.in = strings.NewReader("n\n")
	if err := r.run([]string{"add", "./my-svc"}); err != nil {
		t.Fatalf("add canceled returned error: %v", err)
	}
	for _, want := range []string{"Source:", "Compatibility & Prerequisites:", "Permissions:", "read_only", "Commands:", "start_cmd:", "Install canceled."} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("add preview missing %q:\n%s", want, out.String())
		}
	}
	if _, err := os.Stat(filepath.Join(calicoDir, "plugins", "cli-svc")); !os.IsNotExist(err) {
		t.Fatalf("plugin must NOT be installed when user answered 'n'")
	}

	// 3) `add ./my-svc` confirmed via interactive "y" installs cleanly.
	out.Reset()
	r.in = strings.NewReader("y\n")
	if err := r.run([]string{"add", "./my-svc"}); err != nil {
		t.Fatalf("add confirmed failed: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "✓ Installed cli-svc v1.0.0") {
		t.Fatalf("expected install confirmation, got:\n%s", out.String())
	}

	// 4) `ls` & `info cli-svc`
	out.Reset()
	if err := r.run([]string{"ls", "--refresh"}); err != nil {
		t.Fatalf("ls failed: %v", err)
	}
	if !strings.Contains(out.String(), "cli-svc") || !strings.Contains(out.String(), "1.0.0") {
		t.Fatalf("ls missing cli-svc:\n%s", out.String())
	}

	out.Reset()
	if err := r.run([]string{"info", "cli-svc"}); err != nil {
		t.Fatalf("info failed: %v", err)
	}
	for _, want := range []string{"ID:           cli-svc", "Author:       tester", "access:             read_only", "start_cmd:"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("info output missing %q:\n%s", want, out.String())
		}
	}

	// 5) `start`, `logs`, `restart`, `stop`, `disable`, `enable`
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"start", "cli-svc"}, "state=connected"},
		{[]string{"logs", "cli-svc", "--lines", "10"}, "INFO started ok"},
		{[]string{"restart", "cli-svc"}, "state=connected"},
		{[]string{"stop", "cli-svc"}, "state=disabled"},
		{[]string{"enable", "cli-svc"}, "state=connected"},
		{[]string{"disable", "cli-svc"}, "state=disabled"},
		{[]string{"enable", "cli-svc"}, "state=connected"},
	} {
		out.Reset()
		if err := r.run(tc.args); err != nil {
			t.Fatalf("plugin %v failed: %v\n%s", tc.args, err, out.String())
		}
		if !strings.Contains(out.String(), tc.want) {
			t.Fatalf("plugin %v output missing %q:\n%s", tc.args, tc.want, out.String())
		}
	}

	// 6) `doctor cli-svc` reports healthy (including doctor_cmd)
	out.Reset()
	if err := r.run([]string{"doctor", "cli-svc"}); err != nil {
		t.Fatalf("doctor cli-svc failed: %v\n%s", err, out.String())
	}
	for _, want := range []string{"healthy", "requires.bin:sh", "doctor_cmd", "all self-checks passed"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("doctor output missing %q:\n%s", want, out.String())
		}
	}

	// 7) `update cli-svc` when unchanged -> already up to date.
	out.Reset()
	r.in = strings.NewReader("")
	if err := r.run([]string{"update", "cli-svc"}); err != nil {
		t.Fatalf("update unchanged failed: %v", err)
	}
	if !strings.Contains(out.String(), "already up to date") {
		t.Fatalf("expected already up to date message, got:\n%s", out.String())
	}

	// 8) Upgrade with new install_cmd, modified start_cmd, and read_only -> read_write permission escalation!
	v2Manifest := `{
		"schema_version": 2,
		"id": "cli-svc",
		"name": "CLI Demo Service",
		"description": "Upgraded with new install_cmd and read_write permissions.",
		"kind": "service",
		"version": "1.1.0",
		"author": "tester",
		"license": "MIT",
		"requires": {"os": ["` + runtime.GOOS + `"], "bins": ["sh"]},
		"permissions": {
			"access": "read_write",
			"hub_scopes": ["channel:human"],
			"network": ["api.example.com", "hooks.example.org"],
			"write_confirmation": "owner_only"
		},
		"install_cmd": ["${PLUGIN_DIR}/ctl.sh", "install"],
		"status_cmd": ["${PLUGIN_DIR}/ctl.sh", "status"],
		"start_cmd": ["${PLUGIN_DIR}/ctl.sh", "start", "--extra"],
		"stop_cmd": ["${PLUGIN_DIR}/ctl.sh", "stop"],
		"doctor_cmd": ["${PLUGIN_DIR}/ctl.sh", "doctor"],
		"logs": {"type": "file", "path": "${PLUGIN_DIR}/svc.log", "tail_lines": 50}
	}`
	if err := os.WriteFile(filepath.Join(srcDir, "plugin.json"), []byte(v2Manifest), 0o600); err != nil {
		t.Fatal(err)
	}

	// Declining interactive prompt aborts update while highlighting high-risk diffs.
	out.Reset()
	r.in = strings.NewReader("n\n")
	if err := r.run([]string{"update", "cli-svc"}); err != nil {
		t.Fatalf("update canceled failed: %v", err)
	}
	for _, want := range []string{
		"1.0.0 -> 1.1.0",
		"Security Diff",
		"[HIGH]",
		"install_cmd",
		"start_cmd",
		"permissions.access",
		"permissions.hub_scopes",
		"WARNING: Candidate adds/modifies executable commands or escalates permissions",
		"Update canceled.",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("update diff output missing %q:\n%s", want, out.String())
		}
	}
	// Verify still at 1.0.0.
	out.Reset()
	_ = r.run([]string{"info", "cli-svc"})
	if !strings.Contains(out.String(), "Version:      1.0.0") {
		t.Fatalf("canceled update should not have changed version:\n%s", out.String())
	}

	// Confirming with `--yes` applies update non-interactively.
	out.Reset()
	r.in = strings.NewReader("")
	if err := r.run([]string{"update", "cli-svc", "--yes"}); err != nil {
		t.Fatalf("update --yes failed: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "✓ Updated cli-svc -> v1.1.0") {
		t.Fatalf("expected updated 1.1.0 output, got:\n%s", out.String())
	}
	if _, err := os.Stat(filepath.Join(calicoDir, "plugins", "cli-svc", "install.flag")); err != nil {
		t.Fatalf("expected install_cmd to run during update: %v", err)
	}

	// 9) `remove` (default keeps config backup) + re-add `--yes` + `remove --purge`.
	out.Reset()
	if err := r.run([]string{"remove", "cli-svc"}); err != nil {
		t.Fatalf("remove failed: %v", err)
	}
	if !strings.Contains(out.String(), "config backup preserved") {
		t.Fatalf("expected backup preserved notice:\n%s", out.String())
	}

	out.Reset()
	if err := r.run([]string{"add", "./my-svc", "--yes"}); err != nil {
		t.Fatalf("add --yes failed: %v\n%s", err, out.String())
	}
	out.Reset()
	if err := r.run([]string{"remove", "cli-svc", "--purge"}); err != nil {
		t.Fatalf("remove --purge failed: %v", err)
	}
	if !strings.Contains(out.String(), "purged") {
		t.Fatalf("expected purge notice:\n%s", out.String())
	}
}

func TestPluginLegacyCompatV1ProvidersAgentsCLI(t *testing.T) {
	t.Parallel()
	s, home, calicoDir := newTestPluginServer(t)

	// 1) Legacy v1 plugin (no schema_version, no min_calico_version, no requires, no permissions).
	v1Dir := filepath.Join(calicoDir, "plugins", "legacy-v1-svc")
	writeTestExecutable(t, filepath.Join(v1Dir, "status.sh"), "#!/bin/sh\necho '{\"state\":\"running\",\"summary\":\"v1 ok\"}'\nexit 0\n")
	if err := os.WriteFile(filepath.Join(v1Dir, "plugin.json"), []byte(`{
		"id": "legacy-v1-svc",
		"name": "Legacy V1 Service",
		"description": "Original v1 manifest without v2 fields.",
		"kind": "service",
		"version": "0.1.0",
		"status_cmd": ["${PLUGIN_DIR}/status.sh"]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2) Legacy ~/.calico/providers/*.json and ~/.calico/agents/*.json.
	if err := os.MkdirAll(filepath.Join(calicoDir, "providers"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(calicoDir, "agents"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(calicoDir, "providers", "old-git.json"), []byte(
		`{"kind":"old-git","name":"Old Git","probe":{"cmd":["sh","-c","echo ok"]},"poll_cmd":["echo","[]"]}`,
	), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(calicoDir, "agents", "old-acp.json"), []byte(
		`{"id":"old-acp","label":"Old ACP","protocol":"acp","command":"sh"}`,
	), 0o600); err != nil {
		t.Fatal(err)
	}

	r, out, _ := newTestPluginCLIRunner(t, s, home, calicoDir, home)

	// `ls` lists all 3 cleanly.
	if err := r.run([]string{"ls", "--refresh"}); err != nil {
		t.Fatalf("ls legacy plugins failed: %v", err)
	}
	for _, id := range []string{"legacy-v1-svc", "old-git", "old-acp"} {
		if !strings.Contains(out.String(), id) {
			t.Fatalf("ls missing legacy plugin %q:\n%s", id, out.String())
		}
	}

	// `info` works on both v1 plugin and legacy read-only projections.
	for _, id := range []string{"legacy-v1-svc", "old-git", "old-acp"} {
		out.Reset()
		if err := r.run([]string{"info", id}); err != nil {
			t.Fatalf("info %s failed: %v", id, err)
		}
		if !strings.Contains(out.String(), "ID:           "+id) {
			t.Fatalf("info %s unexpected output:\n%s", id, out.String())
		}
	}

	// `validate` passes on v1 plugin directory (even under --strict, since v1 does not require v2 permissions).
	out.Reset()
	if err := r.run([]string{"validate", "--strict", v1Dir}); err != nil {
		t.Fatalf("validate --strict on legacy v1 plugin failed: %v\n%s", err, out.String())
	}

	// `doctor` passes across all 3 (v1 plugin + legacy provider + legacy agent).
	out.Reset()
	if err := r.run([]string{"doctor"}); err != nil {
		t.Fatalf("doctor on legacy setup failed: %v\n%s", err, out.String())
	}
	for _, id := range []string{"legacy-v1-svc", "old-git", "old-acp"} {
		if !strings.Contains(out.String(), id) {
			t.Fatalf("doctor output missing %q:\n%s", id, out.String())
		}
	}

	// `disable` / `enable` works cleanly on v1 service plugin without start_cmd/stop_cmd.
	out.Reset()
	if err := r.run([]string{"disable", "legacy-v1-svc"}); err != nil {
		t.Fatalf("disable v1 plugin without stop_cmd failed: %v", err)
	}
	out.Reset()
	if err := r.run([]string{"enable", "legacy-v1-svc"}); err != nil {
		t.Fatalf("enable v1 plugin without start_cmd failed: %v", err)
	}
}

func TestPluginCLIEdgeCasesRefPackJSONAndCheck(t *testing.T) {
	t.Parallel()
	s, home, calicoDir := newTestPluginServer(t)

	// 1) Verify `--ref` is forwarded verbatim to /api/super/plugins/install/preview.
	var capturedSource, capturedRef string
	out := &bytes.Buffer{}
	mockRunner := &pluginCLIRunner{
		callAPI: func(method, path string, body any, _ time.Duration) ([]byte, error) {
			if method == "POST" && path == "/api/super/plugins/install/preview" {
				m, _ := body.(map[string]any)
				capturedSource, _ = m["source"].(string)
				capturedRef, _ = m["ref"].(string)
				return json.Marshal(LocalPluginPreviewResponse{
					PreviewToken: "tok-ref-test",
					SourceType:   "git_https",
					ResolvedRef:  capturedRef,
					Commit:       "abc1234",
					Plugins: []LocalPluginPreviewManifest{{
						ID:             "ref-plug",
						Name:           "Ref Plug",
						Description:    "Test ref forwarding",
						Kind:           "service",
						Version:        "1.0.0",
						TargetDir:      "~/.calico/plugins/ref-plug",
						ManifestSHA256: "0123456789abcdef0123456789abcdef",
						Commands:       map[string][]string{"start_cmd": {"${PLUGIN_DIR}/run.sh"}},
					}},
				})
			}
			return nil, fmt.Errorf("unexpected API call: %s %s", method, path)
		},
		in:        strings.NewReader("n\n"),
		out:       out,
		errOut:    &bytes.Buffer{},
		calicoDir: calicoDir,
		home:      home,
		cwd:       home,
	}
	if err := mockRunner.run([]string{"add", "https://github.com/example/calico-plugin-ref.git", "--ref", "v1.2.0"}); err != nil {
		t.Fatalf("add --ref failed: %v", err)
	}
	if capturedSource != "https://github.com/example/calico-plugin-ref.git" || capturedRef != "v1.2.0" {
		t.Fatalf("expected source+ref forwarded, got source=%q ref=%q", capturedSource, capturedRef)
	}
	if !strings.Contains(out.String(), "ref=v1.2.0") || !strings.Contains(out.String(), "commit=abc1234") {
		t.Fatalf("preview output missing ref/commit:\n%s", out.String())
	}

	// 2) Multi-plugin pack validate + insecure 0666 manifest fail + --json output.
	packRoot := t.TempDir()
	_ = os.WriteFile(filepath.Join(packRoot, "calico-plugins.json"), []byte(`{"plugins":["p1/plugin.json","p2/plugin.json"]}`), 0o600)
	_ = os.MkdirAll(filepath.Join(packRoot, "p1"), 0o755)
	_ = os.MkdirAll(filepath.Join(packRoot, "p2"), 0o755)
	_ = os.WriteFile(filepath.Join(packRoot, "p1", "plugin.json"), []byte(`{
		"schema_version": 2,
		"id": "pack-one",
		"name": "Pack One",
		"description": "First plugin in pack.",
		"kind": "service",
		"version": "1.0.0",
		"permissions": {"access": "read_only"}
	}`), 0o600)
	p2Manifest := filepath.Join(packRoot, "p2", "plugin.json")
	_ = os.WriteFile(p2Manifest, []byte(`{
		"schema_version": 2,
		"id": "pack-two",
		"name": "Pack Two",
		"description": "Second plugin in pack with bad perms.",
		"kind": "service",
		"version": "1.0.0",
		"permissions": {"access": "read_only"}
	}`), 0o666)
	_ = os.Chmod(p2Manifest, 0o666)

	r, rOut, _ := newTestPluginCLIRunner(t, s, home, calicoDir, packRoot)
	if err := r.run([]string{"validate", "--json"}); err == nil {
		t.Fatalf("expected pack validate to fail due to 0666 perms on p2/plugin.json")
	}
	var valRes []LocalPluginValidateResult
	if err := json.Unmarshal(rOut.Bytes(), &valRes); err != nil || len(valRes) != 2 {
		t.Fatalf("expected 2 JSON validate results, err=%v out=%s", err, rOut.String())
	}
	if !valRes[0].Valid || valRes[1].Valid {
		t.Fatalf("expected p1 valid & p2 invalid, got %+v", valRes)
	}

	// Fix perms -> pack validate passes.
	_ = os.Chmod(p2Manifest, 0o600)
	rOut.Reset()
	if err := r.run([]string{"validate", packRoot}); err != nil {
		t.Fatalf("pack validate after chmod failed: %v\n%s", err, rOut.String())
	}

	// 3) Install pack-one via --id and check `ls --json`, `info --json`, `doctor --json`, and `update --check`.
	rOut.Reset()
	if err := r.run([]string{"add", packRoot, "--id", "pack-one", "--yes"}); err != nil {
		t.Fatalf("add --id pack-one --yes failed: %v\n%s", err, rOut.String())
	}
	for _, args := range [][]string{
		{"ls", "--json"},
		{"info", "pack-one", "--json"},
		{"doctor", "pack-one", "--json"},
	} {
		rOut.Reset()
		if err := r.run(args); err != nil {
			t.Fatalf("plugin %v failed: %v\n%s", args, err, rOut.String())
		}
		if !json.Valid(rOut.Bytes()) {
			t.Fatalf("plugin %v did not emit valid JSON:\n%s", args, rOut.String())
		}
	}

	// Bump p1 version and run `update pack-one --check`: should preview without applying!
	_ = os.WriteFile(filepath.Join(packRoot, "p1", "plugin.json"), []byte(`{
		"schema_version": 2,
		"id": "pack-one",
		"name": "Pack One",
		"description": "Updated description.",
		"kind": "service",
		"version": "1.2.0",
		"permissions": {"access": "read_write"}
	}`), 0o600)
	rOut.Reset()
	if err := r.run([]string{"update", "pack-one", "--check"}); err != nil {
		t.Fatalf("update --check failed: %v\n%s", err, rOut.String())
	}
	if !strings.Contains(rOut.String(), "1.0.0 -> 1.2.0") || !strings.Contains(rOut.String(), "permissions.access") {
		t.Fatalf("update --check missing version/permission diff:\n%s", rOut.String())
	}
	rOut.Reset()
	_ = r.run([]string{"info", "pack-one"})
	if !strings.Contains(rOut.String(), "Version:      1.0.0") {
		t.Fatalf("update --check must not apply update:\n%s", rOut.String())
	}
}

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=tester",
		"GIT_AUTHOR_EMAIL=tester@example.com",
		"GIT_COMMITTER_NAME=tester",
		"GIT_COMMITTER_EMAIL=tester@example.com",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestPluginUpdateAllMultiSourceSmoothRestartAndSkipNoSource(t *testing.T) {
	t.Parallel()
	s, home, calicoDir := newTestPluginServer(t)
	r, out, _ := newTestPluginCLIRunner(t, s, home, calicoDir, home)

	// 1) Empty install directory returns cleanly without error.
	if err := r.run([]string{"update", "--all"}); err != nil {
		t.Fatalf("update --all on empty plugins failed: %v", err)
	}
	if !strings.Contains(out.String(), "No plugins installed") {
		t.Fatalf("expected empty notice, got:\n%s", out.String())
	}

	// 2) Prepare Source 1: multi-plugin local pack with alpha-svc (running, restart_cmd),
	//    beta-svc (stopped), and gamma-same (unchanged).
	extStateDir := t.TempDir()
	alphaRunFile := filepath.Join(extStateDir, "alpha.running")
	alphaRestartLog := filepath.Join(extStateDir, "alpha.restarts")
	betaRunFile := filepath.Join(extStateDir, "beta.running")
	deltaEventLog := filepath.Join(extStateDir, "delta.events")

	packA := t.TempDir()
	_ = os.WriteFile(filepath.Join(packA, "calico-plugins.json"), []byte(`{"plugins":["alpha/plugin.json","beta/plugin.json","gamma/plugin.json"]}`), 0o600)
	alphaSrc := filepath.Join(packA, "alpha")
	betaSrc := filepath.Join(packA, "beta")
	gammaSrc := filepath.Join(packA, "gamma")
	for _, d := range []string{alphaSrc, betaSrc, gammaSrc} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	alphaCtl := fmt.Sprintf(`#!/bin/sh
STATE="%s"
RLOG="%s"
case "$1" in
  status)
    if [ -f "$STATE" ]; then
      printf '{"state":"running","summary":"alpha up"}\n'
      exit 0
    fi
    printf '{"state":"stopped","summary":"alpha down"}\n'
    exit 3
    ;;
  start)
    echo "on" > "$STATE"
    echo "started alpha"
    exit 0
    ;;
  stop)
    rm -f "$STATE"
    echo "stopped alpha"
    exit 0
    ;;
  restart)
    echo "restarted" >> "$RLOG"
    echo "on" > "$STATE"
    echo "restarted alpha"
    exit 0
    ;;
esac
exit 1
`, alphaRunFile, alphaRestartLog)
	writeTestExecutable(t, filepath.Join(alphaSrc, "ctl.sh"), alphaCtl)
	alphaManifest := func(ver string) string {
		return fmt.Sprintf(`{
			"schema_version": 2,
			"id": "alpha-svc",
			"name": "Alpha Service",
			"description": "Running service with restart_cmd.",
			"kind": "service",
			"version": "%s",
			"status_cmd": ["${PLUGIN_DIR}/ctl.sh", "status"],
			"start_cmd": ["${PLUGIN_DIR}/ctl.sh", "start"],
			"stop_cmd": ["${PLUGIN_DIR}/ctl.sh", "stop"],
			"restart_cmd": ["${PLUGIN_DIR}/ctl.sh", "restart"],
			"config_schema": [{"key": "endpoint", "label": "Endpoint", "type": "string", "default": "http://127.0.0.1:8080"}]
		}`, ver)
	}
	_ = os.WriteFile(filepath.Join(alphaSrc, "plugin.json"), []byte(alphaManifest("1.0.0")), 0o600)

	betaCtl := fmt.Sprintf(`#!/bin/sh
STATE="%s"
case "$1" in
  status)
    if [ -f "$STATE" ]; then
      printf '{"state":"running","summary":"beta up"}\n'
      exit 0
    fi
    printf '{"state":"stopped","summary":"beta down"}\n'
    exit 3
    ;;
  start)
    echo "on" > "$STATE"
    exit 0
    ;;
  stop)
    rm -f "$STATE"
    exit 0
    ;;
esac
exit 1
`, betaRunFile)
	writeTestExecutable(t, filepath.Join(betaSrc, "ctl.sh"), betaCtl)
	betaManifest := func(ver string) string {
		return fmt.Sprintf(`{
			"schema_version": 2,
			"id": "beta-svc",
			"name": "Beta Service",
			"description": "Stopped service that must remain stopped across updates.",
			"kind": "service",
			"version": "%s",
			"status_cmd": ["${PLUGIN_DIR}/ctl.sh", "status"],
			"start_cmd": ["${PLUGIN_DIR}/ctl.sh", "start"],
			"stop_cmd": ["${PLUGIN_DIR}/ctl.sh", "stop"]
		}`, ver)
	}
	_ = os.WriteFile(filepath.Join(betaSrc, "plugin.json"), []byte(betaManifest("1.0.0")), 0o600)

	_ = os.WriteFile(filepath.Join(gammaSrc, "plugin.json"), []byte(`{
		"schema_version": 2,
		"id": "gamma-same",
		"name": "Gamma Same",
		"description": "Unchanged plugin in pack.",
		"kind": "service",
		"version": "1.0.0"
	}`), 0o600)

	// 3) Prepare Source 2: local git repo with credentials in origin URL (must be sanitized)
	//    and a service that stores state inside PLUGIN_DIR (stop_cmd + start_cmd, no restart_cmd).
	repoB := t.TempDir()
	runTestGit(t, repoB, "init", "-b", "main")
	runTestGit(t, repoB, "remote", "add", "origin", "https://user:secret_pass_999@github.com/example/plugin-delta.git")
	deltaCtl := fmt.Sprintf(`#!/bin/sh
STATE="${CALICO_PLUGIN_DIR}/running.state"
ELOG="%s"
case "$1" in
  status)
    if [ -f "$STATE" ]; then
      printf '{"state":"running","summary":"delta up"}\n'
      exit 0
    fi
    printf '{"state":"stopped","summary":"delta down"}\n'
    exit 3
    ;;
  start)
    echo "on" > "$STATE"
    echo "start" >> "$ELOG"
    exit 0
    ;;
  stop)
    rm -f "$STATE"
    echo "stop" >> "$ELOG"
    exit 0
    ;;
esac
exit 1
`, deltaEventLog)
	writeTestExecutable(t, filepath.Join(repoB, "ctl.sh"), deltaCtl)
	deltaManifest := func(ver string) string {
		return fmt.Sprintf(`{
			"schema_version": 2,
			"id": "delta-svc",
			"name": "Delta Git Service",
			"description": "Git-backed service without restart_cmd.",
			"kind": "service",
			"version": "%s",
			"status_cmd": ["${PLUGIN_DIR}/ctl.sh", "status"],
			"start_cmd": ["${PLUGIN_DIR}/ctl.sh", "start"],
			"stop_cmd": ["${PLUGIN_DIR}/ctl.sh", "stop"]
		}`, ver)
	}
	_ = os.WriteFile(filepath.Join(repoB, "plugin.json"), []byte(deltaManifest("0.5.0")), 0o600)
	runTestGit(t, repoB, "add", ".")
	runTestGit(t, repoB, "commit", "-m", "v0.5.0")
	commit1 := runTestGit(t, repoB, "rev-parse", "--short", "HEAD")

	// 4) Install from both sources via `calico plugin add`.
	out.Reset()
	if err := r.run([]string{"add", packA, "--yes"}); err != nil {
		t.Fatalf("add packA failed: %v\n%s", err, out.String())
	}
	out.Reset()
	if err := r.run([]string{"add", repoB, "--yes"}); err != nil {
		t.Fatalf("add repoB failed: %v\n%s", err, out.String())
	}

	// Verify recorded source metadata in .meta.json.
	alphaMeta := readLocalPluginMeta(filepath.Join(calicoDir, "plugins", "alpha-svc"))
	if !alphaMeta.Managed || alphaMeta.Source != packA || alphaMeta.SourceType != "local" || alphaMeta.Subpath != "alpha" || alphaMeta.ManifestSHA256 == "" {
		t.Fatalf("unexpected alpha-svc meta: %+v", alphaMeta)
	}
	deltaMeta := readLocalPluginMeta(filepath.Join(calicoDir, "plugins", "delta-svc"))
	if !deltaMeta.Managed || deltaMeta.Source != repoB || deltaMeta.SourceType != "local" ||
		deltaMeta.Ref != "main" || deltaMeta.Commit != commit1 ||
		deltaMeta.RepoURL != "https://github.com/example/plugin-delta.git" || deltaMeta.ManifestSHA256 == "" {
		t.Fatalf("unexpected delta-svc meta: %+v", deltaMeta)
	}
	if strings.Contains(deltaMeta.RepoURL, "secret_pass_999") {
		t.Fatalf("delta-svc repo_url leaked credentials: %q", deltaMeta.RepoURL)
	}

	// Save config on alpha-svc so we verify it survives batch update.
	if _, _, err := s.sup.plugins.SaveConfig(context.Background(), "alpha-svc", LocalPluginConfigSaveRequest{
		Values: map[string]any{"endpoint": "http://127.0.0.1:9876"},
	}); err != nil {
		t.Fatalf("save alpha-svc config: %v", err)
	}

	// 5) Add manual local plugin (no .meta.json), dev symlink plugin, and legacy read-only provider.
	manualDir := filepath.Join(calicoDir, "plugins", "manual-local")
	if err := os.MkdirAll(manualDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(manualDir, "plugin.json"), []byte(`{
		"id": "manual-local",
		"name": "Manual Local",
		"description": "Manually placed local plugin without recorded source.",
		"kind": "service",
		"version": "0.1.0"
	}`), 0o600)

	devSymTarget := t.TempDir()
	_ = os.WriteFile(filepath.Join(devSymTarget, "plugin.json"), []byte(`{
		"id": "dev-symlink",
		"name": "Dev Symlink",
		"description": "Developer symlinked plugin.",
		"kind": "service",
		"version": "0.2.0"
	}`), 0o600)
	if err := os.Symlink(devSymTarget, filepath.Join(calicoDir, "plugins", "dev-symlink")); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(calicoDir, "providers"), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(calicoDir, "providers", "legacy-prov.json"), []byte(
		`{"kind":"legacy-prov","name":"Legacy Prov","probe":{"cmd":["sh","-c","echo ok"]},"poll_cmd":["echo","[]"]}`,
	), 0o600)

	// Start alpha-svc and delta-svc; leave beta-svc stopped.
	if err := r.run([]string{"start", "alpha-svc"}); err != nil {
		t.Fatalf("start alpha-svc: %v", err)
	}
	if err := r.run([]string{"start", "delta-svc"}); err != nil {
		t.Fatalf("start delta-svc: %v", err)
	}
	_ = os.WriteFile(deltaEventLog, nil, 0o600)

	// 6) Run `update --all` when everything is up to date -> no error, manual/symlink/legacy clearly skipped.
	out.Reset()
	if err := r.run([]string{"update", "--all"}); err != nil {
		t.Fatalf("update --all when up-to-date failed: %v\n%s", err, out.String())
	}
	for _, want := range []string{
		"alpha-svc: up to date",
		"beta-svc: up to date",
		"delta-svc: up to date",
		"gamma-same: up to date",
		"manual-local: skipped",
		"dev-symlink: skipped",
		"legacy-prov: skipped",
		"Summary: 0 updated, 4 up to date, 3 skipped, 0 failed",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("up-to-date update --all output missing %q:\n%s", want, out.String())
		}
	}

	// 7) Bump upstream versions across both sources (leaving gamma-same unchanged).
	_ = os.WriteFile(filepath.Join(alphaSrc, "plugin.json"), []byte(alphaManifest("1.2.0")), 0o600)
	_ = os.WriteFile(filepath.Join(betaSrc, "plugin.json"), []byte(betaManifest("1.1.0")), 0o600)
	_ = os.WriteFile(filepath.Join(repoB, "plugin.json"), []byte(deltaManifest("0.6.0")), 0o600)
	runTestGit(t, repoB, "add", ".")
	runTestGit(t, repoB, "commit", "-m", "v0.6.0")
	commit2 := runTestGit(t, repoB, "rev-parse", "--short", "HEAD")

	// 8) `--all --check` previews diffs without applying.
	out.Reset()
	if err := r.run([]string{"update", "--all", "--check"}); err != nil {
		t.Fatalf("update --all --check failed: %v\n%s", err, out.String())
	}
	for _, want := range []string{
		"alpha-svc: 1.0.0 -> 1.2.0",
		"beta-svc: 1.0.0 -> 1.1.0",
		fmt.Sprintf("delta-svc: 0.5.0 -> 0.6.0 (commit %s -> %s)", commit1, commit2),
		"gamma-same: up to date (1.0.0)",
		"manual-local: skipped",
		"Summary: 3 update(s) available, 1 up to date, 3 skipped, 0 failed",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("update --all --check missing %q:\n%s", want, out.String())
		}
	}

	// 9) Interactive decline (`n`) cancels cleanly without applying.
	out.Reset()
	r.in = strings.NewReader("n\n")
	if err := r.run([]string{"update", "--all"}); err != nil {
		t.Fatalf("update --all cancel failed: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "Update canceled.") {
		t.Fatalf("expected cancel message:\n%s", out.String())
	}
	out.Reset()
	_ = r.run([]string{"info", "alpha-svc"})
	if !strings.Contains(out.String(), "Version:      1.0.0") {
		t.Fatalf("canceled update --all must not change alpha-svc version:\n%s", out.String())
	}

	// 10) Apply `update --all --yes`: upgrades all 3, smoothly restarts alpha-svc & delta-svc,
	//     keeps beta-svc stopped, skips manual/symlink/legacy cleanly with zero error!
	out.Reset()
	r.in = strings.NewReader("")
	if err := r.run([]string{"update", "--all", "--yes"}); err != nil {
		t.Fatalf("update --all --yes failed: %v\n%s", err, out.String())
	}
	for _, want := range []string{
		"✓ alpha-svc: 1.0.0 -> 1.2.0 (connected, restarted)",
		"✓ beta-svc: 1.0.0 -> 1.1.0 (disabled)",
		fmt.Sprintf("✓ delta-svc: 0.5.0 -> 0.6.0 (commit %s -> %s) (connected, restarted)", commit1, commit2),
		"· gamma-same: up to date (1.0.0)",
		"- manual-local: skipped",
		"- dev-symlink: skipped",
		"- legacy-prov: skipped",
		"Summary: 3 updated (2 restarted), 1 up to date, 3 skipped, 0 failed",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("update --all --yes output missing %q:\n%s", want, out.String())
		}
	}

	// Verify smooth restarts actually occurred & stopped service stayed stopped.
	alphaRestarts, err := os.ReadFile(alphaRestartLog)
	if err != nil || !strings.Contains(string(alphaRestarts), "restarted") {
		t.Fatalf("expected alpha-svc restart_cmd to run, err=%v log=%q", err, string(alphaRestarts))
	}
	deltaEvents, err := os.ReadFile(deltaEventLog)
	if err != nil || strings.TrimSpace(string(deltaEvents)) != "stop\nstart" {
		t.Fatalf("expected delta-svc pre-swap stop + post-swap start, err=%v events=%q", err, string(deltaEvents))
	}
	if _, err := os.Stat(betaRunFile); !os.IsNotExist(err) {
		t.Fatalf("stopped beta-svc must NOT be started during update")
	}

	// Verify config preserved on alpha-svc and updated meta recorded on delta-svc.
	cfg, err := s.sup.plugins.GetConfig("alpha-svc")
	if err != nil || cfg.Values["endpoint"] != "http://127.0.0.1:9876" {
		t.Fatalf("alpha-svc config not preserved: err=%v cfg=%+v", err, cfg)
	}
	deltaMetaAfter := readLocalPluginMeta(filepath.Join(calicoDir, "plugins", "delta-svc"))
	if deltaMetaAfter.Commit != commit2 {
		t.Fatalf("expected delta-svc meta commit %s, got %+v", commit2, deltaMetaAfter)
	}

	// Verify `info delta-svc` shows source metadata without leaking credentials.
	out.Reset()
	if err := r.run([]string{"info", "delta-svc"}); err != nil {
		t.Fatalf("info delta-svc failed: %v", err)
	}
	for _, want := range []string{"Version:      0.6.0", "Source type:  local", "Source repo:  https://github.com/example/plugin-delta.git"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("info delta-svc missing %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "secret_pass_999") {
		t.Fatalf("info delta-svc leaked credentials:\n%s", out.String())
	}
}

func TestPluginUpdateAllPartialFailuresAndSummary(t *testing.T) {
	t.Parallel()
	s, home, calicoDir := newTestPluginServer(t)
	r, out, _ := newTestPluginCLIRunner(t, s, home, calicoDir, home)

	makeSimple := func(dir, id, ver string, updateCmd []string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		mf := LocalPluginManifest{
			SchemaVersion: 2,
			ID:            id,
			Name:          id,
			Description:   "Partial failure test plugin " + id,
			Kind:          "service",
			Version:       ver,
			UpdateCmd:     updateCmd,
		}
		b, _ := json.MarshalIndent(mf, "", "  ")
		if err := os.WriteFile(filepath.Join(dir, "plugin.json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	srcOK := filepath.Join(t.TempDir(), "ok-svc")
	srcSame := filepath.Join(t.TempDir(), "same-svc")
	srcGone := filepath.Join(t.TempDir(), "missing-src")
	srcBadHook := filepath.Join(t.TempDir(), "bad-hook")

	makeSimple(srcOK, "ok-svc", "1.0.0", nil)
	makeSimple(srcSame, "same-svc", "1.0.0", nil)
	makeSimple(srcGone, "missing-src", "1.0.0", nil)
	makeSimple(srcBadHook, "bad-hook", "1.0.0", nil)

	for _, src := range []string{srcOK, srcSame, srcGone, srcBadHook} {
		out.Reset()
		if err := r.run([]string{"add", src, "--yes"}); err != nil {
			t.Fatalf("add %s failed: %v\n%s", src, err, out.String())
		}
	}

	// Add manual no-source plugin.
	makeSimple(filepath.Join(calicoDir, "plugins", "manual-svc"), "manual-svc", "0.1.0", nil)

	// Prepare mutations:
	// - ok-svc: clean bump 1.0.0 -> 1.1.0
	// - same-svc: unchanged
	// - missing-src: delete upstream source directory (fails during check phase)
	// - bad-hook: bump 1.0.0 -> 1.1.0 with failing update_cmd (fails during apply phase)
	makeSimple(srcOK, "ok-svc", "1.1.0", nil)
	if err := os.RemoveAll(srcGone); err != nil {
		t.Fatal(err)
	}
	writeTestExecutable(t, filepath.Join(srcBadHook, "fail.sh"), "#!/bin/sh\necho 'hook exploded' >&2\nexit 1\n")
	makeSimple(srcBadHook, "bad-hook", "1.1.0", []string{"${PLUGIN_DIR}/fail.sh"})

	// Check invalid flag combinations first.
	for _, badArgs := range [][]string{
		{"update", "--all", "ok-svc"},
		{"update", "--all", "--source", srcOK},
		{"update", "--all", "--ref", "main"},
		{"update", "--all", "--json"},
	} {
		if err := r.run(badArgs); err == nil {
			t.Fatalf("expected error for invalid args %v", badArgs)
		}
	}

	// `--all --check --json` emits valid JSON and returns error because missing-src failed check.
	out.Reset()
	checkErr := r.run([]string{"update", "--all", "--check", "--json"})
	if checkErr == nil {
		t.Fatalf("expected non-nil error from --check when missing-src fails")
	}
	var checkResp LocalPluginBatchUpdateResponse
	if err := json.Unmarshal(out.Bytes(), &checkResp); err != nil {
		t.Fatalf("invalid JSON from update --all --check --json: %v\n%s", err, out.String())
	}
	if checkResp.Summary.UpdateAvailable != 2 || checkResp.Summary.UpToDate != 1 || checkResp.Summary.Skipped != 1 || checkResp.Summary.Failed != 1 {
		t.Fatalf("unexpected check summary: %+v", checkResp.Summary)
	}

	// Run `update --all --yes`: ok-svc MUST still upgrade despite both missing-src and bad-hook failing!
	out.Reset()
	err := r.run([]string{"update", "--all", "--yes"})
	if err == nil || !strings.Contains(err.Error(), "failed for 2 plugin(s)") {
		t.Fatalf("expected partial failure summary error (2 failed), got err=%v\n%s", err, out.String())
	}
	for _, want := range []string{
		"✓ ok-svc: 1.0.0 -> 1.1.0",
		"· same-svc: up to date (1.0.0)",
		"- manual-svc: skipped",
		"✗ missing-src: failed",
		"✗ bad-hook: failed",
		"hook exploded",
		"Summary: 1 updated, 1 up to date, 1 skipped, 2 failed",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("partial failure output missing %q:\n%s", want, out.String())
		}
	}

	// Verify ok-svc actually upgraded to 1.1.0.
	out.Reset()
	if err := r.run([]string{"info", "ok-svc"}); err != nil {
		t.Fatalf("info ok-svc: %v", err)
	}
	if !strings.Contains(out.String(), "Version:      1.1.0") {
		t.Fatalf("ok-svc must have updated to 1.1.0 despite sibling failures:\n%s", out.String())
	}
}

func TestPluginSingleUpdateSourceOverrideAndNoRestart(t *testing.T) {
	t.Parallel()
	s, home, calicoDir := newTestPluginServer(t)
	r, out, _ := newTestPluginCLIRunner(t, s, home, calicoDir, home)

	// 1) Manual plugin without source rejects plain `update <id>`,
	//    then attaches source cleanly via `update <id> --source <dir> --yes`.
	manualDir := filepath.Join(calicoDir, "plugins", "manual-one")
	if err := os.MkdirAll(manualDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(manualDir, "plugin.json"), []byte(`{
		"schema_version": 2,
		"id": "manual-one",
		"name": "Manual One",
		"description": "Initially installed manually.",
		"kind": "service",
		"version": "1.0.0"
	}`), 0o600)

	if err := r.run([]string{"update", "manual-one", "--yes"}); err == nil {
		t.Fatalf("expected error updating unmanaged plugin without --source")
	}

	srcDir := filepath.Join(t.TempDir(), "manual-one-src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(srcDir, "plugin.json"), []byte(`{
		"schema_version": 2,
		"id": "manual-one",
		"name": "Manual One",
		"description": "Now tracked via --source.",
		"kind": "service",
		"version": "1.0.0"
	}`), 0o600)

	out.Reset()
	if err := r.run([]string{"update", "manual-one", "--source", srcDir, "--yes"}); err != nil {
		t.Fatalf("update --source failed: %v\n%s", err, out.String())
	}
	meta := readLocalPluginMeta(manualDir)
	if !meta.Managed || meta.Source != srcDir {
		t.Fatalf("expected .meta.json updated with source %q, got %+v", srcDir, meta)
	}

	// Bump upstream and verify plain single `update manual-one --yes --json` now works automatically!
	_ = os.WriteFile(filepath.Join(srcDir, "plugin.json"), []byte(`{
		"schema_version": 2,
		"id": "manual-one",
		"name": "Manual One",
		"description": "Upgraded automatically after source attachment.",
		"kind": "service",
		"version": "1.1.0"
	}`), 0o600)
	out.Reset()
	if err := r.run([]string{"update", "manual-one", "--yes", "--json"}); err != nil {
		t.Fatalf("update manual-one --yes --json failed: %v\n%s", err, out.String())
	}
	var updJSON LocalPluginUpdateResponse
	if err := json.Unmarshal(out.Bytes(), &updJSON); err != nil {
		t.Fatalf("invalid JSON response: %v\n%s", err, out.String())
	}
	if updJSON.PreviousVersion != "1.0.0" || updJSON.LatestVersion != "1.1.0" {
		t.Fatalf("expected 1.0.0 -> 1.1.0 in JSON response, got %+v", updJSON)
	}

	// 2) Running service with `--no-restart` upgrades files WITHOUT invoking restart_cmd.
	extDir := t.TempDir()
	runFlag := filepath.Join(extDir, "nr.running")
	restartLog := filepath.Join(extDir, "nr.restarts")
	nrSrc := filepath.Join(t.TempDir(), "nr-svc")
	if err := os.MkdirAll(nrSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestExecutable(t, filepath.Join(nrSrc, "ctl.sh"), fmt.Sprintf(`#!/bin/sh
STATE="%s"
RLOG="%s"
case "$1" in
  status)
    if [ -f "$STATE" ]; then printf '{"state":"running"}\n'; exit 0; fi
    printf '{"state":"stopped"}\n'; exit 3 ;;
  start) echo on > "$STATE"; exit 0 ;;
  stop) rm -f "$STATE"; exit 0 ;;
  restart) echo restarted >> "$RLOG"; exit 0 ;;
esac
exit 1
`, runFlag, restartLog))
	nrMF := func(ver string) string {
		return fmt.Sprintf(`{
			"schema_version": 2,
			"id": "nr-svc",
			"name": "No Restart Svc",
			"description": "Verifies --no-restart flag.",
			"kind": "service",
			"version": "%s",
			"status_cmd": ["${PLUGIN_DIR}/ctl.sh", "status"],
			"start_cmd": ["${PLUGIN_DIR}/ctl.sh", "start"],
			"stop_cmd": ["${PLUGIN_DIR}/ctl.sh", "stop"],
			"restart_cmd": ["${PLUGIN_DIR}/ctl.sh", "restart"]
		}`, ver)
	}
	_ = os.WriteFile(filepath.Join(nrSrc, "plugin.json"), []byte(nrMF("1.0.0")), 0o600)
	if err := r.run([]string{"add", nrSrc, "--yes"}); err != nil {
		t.Fatalf("add nr-svc: %v", err)
	}
	if err := r.run([]string{"start", "nr-svc"}); err != nil {
		t.Fatalf("start nr-svc: %v", err)
	}
	_ = os.WriteFile(filepath.Join(nrSrc, "plugin.json"), []byte(nrMF("1.1.0")), 0o600)
	out.Reset()
	if err := r.run([]string{"update", "nr-svc", "--no-restart", "--yes"}); err != nil {
		t.Fatalf("update nr-svc --no-restart failed: %v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "restarted") {
		t.Fatalf("--no-restart must not report restarted:\n%s", out.String())
	}
	if _, err := os.Stat(restartLog); !os.IsNotExist(err) {
		t.Fatalf("--no-restart must not execute restart_cmd")
	}
}
