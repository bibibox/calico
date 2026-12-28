package calico

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMergeNoProxyList(t *testing.T) {
	t.Parallel()
	loopback := "127.0.0.1,localhost,::1"

	cases := []struct {
		name string
		raw  []string
		want string
	}{
		{"empty gets loopback guard", nil, loopback},
		{"single empty string", []string{""}, loopback},
		{"preserves existing and dedupes loopback", []string{"example.com, 127.0.0.1"}, "example.com,127.0.0.1,localhost,::1"},
		{"merges both cases and trims whitespace", []string{"example.com, ", "  foo.local ,bar"}, "example.com,foo.local,bar," + loopback},
		{"case-insensitive dedupe keeps first spelling", []string{"Example.COM,example.com"}, "Example.COM," + loopback},
		{"cidr entry is distinct from loopback literal", []string{"127.0.0.0/8"}, "127.0.0.0/8," + loopback},
		{"tabs and cr stripped", []string{"\texample.com\r\n,\nfoo"}, "example.com,foo," + loopback},
		{"all loopback already present", []string{"localhost,::1,127.0.0.1"}, "localhost,::1,127.0.0.1"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := mergeNoProxyList(tc.raw...)
			if got != tc.want {
				t.Fatalf("mergeNoProxyList(%v) = %q, want %q", tc.raw, got, tc.want)
			}
			// Idempotency: merging the merged string again must be a no-op.
			if again := mergeNoProxyList(got); again != got {
				t.Fatalf("merge not idempotent:\nfirst:  %q\nsecond: %q", got, again)
			}
		})
	}
}

func TestBuildServiceProxyKVs(t *testing.T) {
	t.Parallel()

	t.Run("all eight names captured with merged dual no_proxy", func(t *testing.T) {
		t.Parallel()
		env := []string{
			"http_proxy=http://proxy.example.com:3128",
			"HTTP_PROXY=http://proxy.example.com:3128",
			"https_proxy=http://proxy.example.com:8080",
			"HTTPS_PROXY=http://proxy.example.com:8080",
			"all_proxy=socks5://proxy.example.com:1080",
			"ALL_PROXY=socks5://proxy.example.com:1080",
			"no_proxy=" + "example.com,127.0.0.1",
			"NO_PROXY=example.org",
			"PATH=/usr/bin:/bin",
		}
		kvs := buildServiceProxyKVs(env)
		if len(kvs) != 8 {
			t.Fatalf("got %d kvs %+v, want 8 (6 endpoints + no_proxy pair)", len(kvs), kvs)
		}
		wantKeys := []string{
			"http_proxy", "HTTP_PROXY", "https_proxy", "HTTPS_PROXY", "all_proxy", "ALL_PROXY",
			"no_proxy", "NO_PROXY",
		}
		for i, wantKey := range wantKeys {
			if kvs[i].Key != wantKey {
				t.Errorf("kv[%d].Key = %q, want %q", i, kvs[i].Key, wantKey)
			}
		}
		wantNP := "example.com,127.0.0.1,example.org,localhost,::1"
		if kvs[6].Value != wantNP || kvs[7].Value != wantNP {
			t.Fatalf("dual no_proxy = %q / %q, want %q", kvs[6].Value, kvs[7].Value, wantNP)
		}
	})

	t.Run("lowercase endpoint only still writes both no_proxy cases", func(t *testing.T) {
		t.Parallel()
		kvs := buildServiceProxyKVs([]string{"http_proxy=http://proxy.example.com:3128"})
		if len(kvs) != 3 {
			t.Fatalf("got %+v, want http_proxy + no_proxy + NO_PROXY", kvs)
		}
		if kvs[0].Key != "http_proxy" || kvs[0].Value != "http://proxy.example.com:3128" {
			t.Fatalf("unexpected endpoint kv: %+v", kvs[0])
		}
		if kvs[1].Key != "no_proxy" || kvs[2].Key != "NO_PROXY" {
			t.Fatalf("expected dual no_proxy keys, got %+v", kvs)
		}
		for _, kv := range kvs[1:] {
			for _, lb := range []string{"127.0.0.1", "localhost", "::1"} {
				if !strings.Contains(kv.Value, lb) {
					t.Errorf("%s=%s missing loopback %s", kv.Key, kv.Value, lb)
				}
			}
		}
	})

	t.Run("no endpoint proxy means nothing to sync", func(t *testing.T) {
		t.Parallel()
		if got := buildServiceProxyKVs([]string{"no_proxy=example.com", "NO_PROXY=example.org", "PATH=/bin"}); got != nil {
			t.Fatalf("expected nil without endpoint proxy, got %+v", got)
		}
		if got := buildServiceProxyKVs(nil); got != nil {
			t.Fatalf("expected nil for empty env, got %+v", got)
		}
	})

	t.Run("empty and whitespace values skipped", func(t *testing.T) {
		t.Parallel()
		kvs := buildServiceProxyKVs([]string{"HTTP_PROXY=", "https_proxy=   ", "all_proxy=http://proxy.example.com:1080"})
		if len(kvs) != 3 {
			t.Fatalf("got %+v, want all_proxy + no_proxy pair only", kvs)
		}
		if kvs[0].Key != "all_proxy" {
			t.Fatalf("first kv = %+v, want all_proxy", kvs[0])
		}
	})

	t.Run("collectProxyEnv sees all eight names raw", func(t *testing.T) {
		t.Parallel()
		env := make([]string, 0, 8)
		for _, k := range proxyEnvNames {
			env = append(env, k+"=http://proxy.example.com:3128")
		}
		got := collectProxyEnv(env)
		if len(got) != 8 {
			t.Fatalf("collectProxyEnv returned %d entries, want 8: %+v", len(got), got)
		}
	})
}

func TestEscapeSystemdEnvValue(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"http://proxy.example.com:3128": "http://proxy.example.com:3128",
		`a"b\c%d`:                       `a\"b\\c%%d`,
		"line1\r\nline2":                "line1line2",
	}
	for in, want := range cases {
		if got := escapeSystemdEnvValue(in); got != want {
			t.Errorf("escapeSystemdEnvValue(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRenderSystemdProxyDropin(t *testing.T) {
	t.Parallel()
	kvs := []envKV{
		{Key: "http_proxy", Value: "http://proxy.example.com:3128"},
		{Key: "no_proxy", Value: "example.com,127.0.0.1,localhost,::1"},
		{Key: "NO_PROXY", Value: "example.com,127.0.0.1,localhost,::1"},
	}
	out := renderSystemdProxyDropin(kvs)
	for _, want := range []string{
		"[Service]",
		`Environment="http_proxy=http://proxy.example.com:3128"`,
		`Environment="no_proxy=example.com,127.0.0.1,localhost,::1"`,
		"Managed by `calico service sync-env`",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("drop-in render missing %q\nfull:\n%s", want, out)
		}
	}
	// The drop-in must never carry an ExecStart directive (custom unit config
	// stays in the main/transient unit). Prose mentions of the word in the
	// header comment are fine; only an actual `ExecStart=` line is forbidden.
	if strings.Contains(out, "ExecStart=") {
		t.Errorf("drop-in must not contain an ExecStart directive:\n%s", out)
	}
	for _, line := range strings.Split(out, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "ExecStart") {
			t.Errorf("drop-in must not define ExecStart on a line: %q", line)
		}
	}
}

func TestMergePlistEnvironment(t *testing.T) {
	t.Parallel()

	basePlist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>com.calico.hub</string>
  <key>ProgramArguments</key>
  <array>
    <string>/home/u/.local/bin/calico</string>
    <string>serve</string>
  </array>
  <key>EnvironmentVariables</key>
  <dict><key>PATH</key><string>/home/u/.local/bin:/usr/bin:/bin</string><key>CALICO_CUSTOM</key><string>keep-me</string></dict>
  <key>RunAtLoad</key><true/>
</dict>
</plist>`

	kvs := []envKV{
		{Key: "http_proxy", Value: "http://proxy.example.com:3128"},
		{Key: "HTTPS_PROXY", Value: "http://proxy.example.com:8080"},
		{Key: "no_proxy", Value: "example.com,127.0.0.1,localhost,::1"},
		{Key: "NO_PROXY", Value: "example.com,127.0.0.1,localhost,::1"},
	}

	t.Run("merges proxy keys while preserving PATH and custom vars", func(t *testing.T) {
		t.Parallel()
		got, err := mergePlistEnvironment(basePlist, kvs)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			`<key>Label</key><string>com.calico.hub</string>`,
			`<key>PATH</key><string>/home/u/.local/bin:/usr/bin:/bin</string>`,
			`<key>CALICO_CUSTOM</key><string>keep-me</string>`,
			`<key>RunAtLoad</key><true/>`,
			`<key>http_proxy</key><string>http://proxy.example.com:3128</string>`,
			`<key>HTTPS_PROXY</key><string>http://proxy.example.com:8080</string>`,
			`<key>no_proxy</key><string>example.com,127.0.0.1,localhost,::1</string>`,
			`<key>NO_PROXY</key><string>example.com,127.0.0.1,localhost,::1</string>`,
		} {
			if !strings.Contains(got, want) {
				t.Errorf("merged plist missing %q\nmerged:\n%s", want, got)
			}
		}
		// XML escaping of special chars in values.
		escaped, err := mergePlistEnvironment(basePlist, []envKV{{Key: "http_proxy", Value: `http://p/?a=1&b=<2>`}})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(escaped, `<key>http_proxy</key><string>http://p/?a=1&amp;b=&lt;2&gt;</string>`) {
			t.Errorf("plist value not XML-escaped:\n%s", escaped)
		}
	})

	t.Run("rerun refreshes values without duplicating managed keys", func(t *testing.T) {
		t.Parallel()
		first, err := mergePlistEnvironment(basePlist, kvs)
		if err != nil {
			t.Fatal(err)
		}
		changed := []envKV{
			{Key: "http_proxy", Value: "http://proxy2.example.com:3128"},
			{Key: "no_proxy", Value: "new.example,127.0.0.1,localhost,::1"},
			{Key: "NO_PROXY", Value: "new.example,127.0.0.1,localhost,::1"},
		}
		second, err := mergePlistEnvironment(first, changed)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(second, "proxy.example.com") {
			t.Errorf("old proxy value must be replaced, got:\n%s", second)
		}
		if !strings.Contains(second, `<key>http_proxy</key><string>http://proxy2.example.com:3128</string>`) {
			t.Errorf("new proxy value missing:\n%s", second)
		}
		for _, key := range []string{"http_proxy", "no_proxy", "NO_PROXY", "PATH", "CALICO_CUSTOM"} {
			if n := strings.Count(second, "<key>"+key+"</key>"); n != 1 {
				t.Errorf("key %q appears %d times after rerun, want 1", key, n)
			}
		}
	})

	t.Run("inserts dict when EnvironmentVariables absent", func(t *testing.T) {
		t.Parallel()
		noEnv := `<?xml version="1.0"?>
<plist version="1.0">
<dict>
  <key>Label</key><string>com.calico.hub</string>
  <key>RunAtLoad</key><true/>
</dict>
</plist>`
		got, err := mergePlistEnvironment(noEnv, kvs)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(got, "<key>EnvironmentVariables</key>") {
			t.Fatalf("EnvironmentVariables dict not inserted:\n%s", got)
		}
		if !strings.Contains(got, `<key>http_proxy</key><string>http://proxy.example.com:3128</string>`) {
			t.Fatalf("proxy pair missing from inserted dict:\n%s", got)
		}
		if !strings.Contains(got, `<key>RunAtLoad</key><true/>`) {
			t.Fatalf("existing keys must survive insertion:\n%s", got)
		}
		// The inserted plist must remain well-formed enough for the depth scanner
		// to find the top-level close and a second merge to work.
		again, err := mergePlistEnvironment(got, kvs)
		if err != nil {
			t.Fatalf("second merge after insertion failed: %v", err)
		}
		if n := strings.Count(again, "<key>http_proxy</key>"); n != 1 {
			t.Fatalf("http_proxy count after re-merge = %d, want 1", n)
		}
	})

	t.Run("rejects plist without top-level dict", func(t *testing.T) {
		t.Parallel()
		if _, err := mergePlistEnvironment("<plist/>", kvs); err == nil {
			t.Fatal("expected error for plist without dict")
		}
	})
}

// writeMockSystemctl creates a mock systemctl on PATH that logs every call and
// answers `show ... LoadState` with "loaded".
func writeMockSystemctl(t *testing.T, mockDir, logPath string) {
	t.Helper()
	body := "#!/bin/sh\n" +
		"echo \"$*\" >> " + shellQuote(logPath) + "\n" +
		`if [ "$1" = "--user" ] && [ "$2" = "show" ]; then echo loaded; fi` + "\n" +
		"exit 0\n"
	if err := writeExecFile(filepath.Join(mockDir, "systemctl"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// setServiceGOOS pins the service platform seam for one test and restores it.
// Callers use t.Setenv, so they never run in parallel with other tests.
func setServiceGOOS(t *testing.T, goos string) {
	t.Helper()
	old := serviceGOOS
	serviceGOOS = goos
	t.Cleanup(func() { serviceGOOS = old })
}

func readMockLog(t *testing.T, logPath string) string {
	t.Helper()
	b, err := os.ReadFile(logPath)
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		t.Fatal(err)
	}
	return string(b)
}

// TestCLIServiceSyncEnvLinux drives the real `calico service sync-env` command
// (flag parsing + orchestration + real exec of a mock systemctl) against an
// isolated HOME/XDG with fake proxy values. It asserts the non-destructive
// drop-in content, loopback guard, and daemon-reload/restart calls.
func TestCLIServiceSyncEnvLinux(t *testing.T) {
	setServiceGOOS(t, "linux")
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	config := filepath.Join(tmp, "config")
	mockDir := filepath.Join(tmp, "mockbin")
	logPath := filepath.Join(tmp, "systemctl-calls.log")
	for _, d := range []string{home, config, mockDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeMockSystemctl(t, mockDir, logPath)

	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("PATH", mockDir+":"+os.Getenv("PATH"))

	// Controlled environment (not os.Environ) so exact merged content is
	// deterministic regardless of the test runner's own proxy variables.
	env := []string{
		"http_proxy=http://proxy.example.com:3128",
		"HTTPS_PROXY=http://proxy.example.com:8080",
		"NO_PROXY=example.com",
		"PATH=/usr/bin:/bin",
	}
	var out strings.Builder
	err := runServiceSyncEnv(serviceSyncOptions{Target: "auto"}, env, &out)
	if err != nil {
		t.Fatalf("runServiceSyncEnv: %v\noutput:\n%s", err, out.String())
	}
	stdout := out.String()
	if !strings.Contains(stdout, "calico-hub") {
		t.Fatalf("output should name the resolved calico-hub target:\n%s", stdout)
	}
	// Values must never be printed on a real run (only key names + paths).
	if strings.Contains(stdout, "proxy.example.com") {
		t.Fatalf("real-run output must not leak proxy values:\n%s", stdout)
	}
	if !strings.Contains(stdout, "http_proxy") && !strings.Contains(stdout, "HTTP_PROXY") {
		t.Fatalf("output should list synced key names:\n%s", stdout)
	}

	dropin := filepath.Join(config, "systemd", "user", "calico-hub.service.d", proxyDropinName)
	body, err := os.ReadFile(dropin)
	if err != nil {
		t.Fatalf("drop-in not written: %v", err)
	}
	got := string(body)
	for _, want := range []string{
		"[Service]",
		`Environment="http_proxy=http://proxy.example.com:3128"`,
		`Environment="HTTPS_PROXY=http://proxy.example.com:8080"`,
		`Environment="no_proxy=example.com,127.0.0.1,localhost,::1"`,
		`Environment="NO_PROXY=example.com,127.0.0.1,localhost,::1"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("drop-in missing %q\n%s", want, got)
		}
	}
	if strings.Contains(got, "ExecStart=") {
		t.Errorf("drop-in must not define an ExecStart directive (custom unit config is preserved):\n%s", got)
	}
	for _, line := range strings.Split(got, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "ExecStart") {
			t.Errorf("drop-in must not define ExecStart on a line: %q", line)
		}
	}

	log := readMockLog(t, logPath)
	if !strings.Contains(log, "--user show -p LoadState --value calico-hub") {
		t.Errorf("auto detection should query LoadState for calico-hub, log:\n%s", log)
	}
	if !strings.Contains(log, "--user daemon-reload") {
		t.Errorf("expected daemon-reload call, log:\n%s", log)
	}
	if !strings.Contains(log, "--user restart calico-hub") {
		t.Errorf("expected restart calico-hub call, log:\n%s", log)
	}

	// Idempotent refresh: run again with the same env; drop-in stays a single
	// managed file with identical content.
	out2 := &strings.Builder{}
	if err := runServiceSyncEnv(serviceSyncOptions{Target: "hub"}, env, out2); err != nil {
		t.Fatalf("second sync failed: %v", err)
	}
	body2, _ := os.ReadFile(dropin)
	if string(body2) != got {
		t.Fatalf("drop-in content changed on rerun with same env:\nfirst:\n%s\nsecond:\n%s", got, body2)
	}
}

// TestCLIServiceSyncEnvWrapper exercises cliService itself (flag parsing and
// the os.Environ capture seam) through the registered command entry.
func TestCLIServiceSyncEnvWrapper(t *testing.T) {
	setServiceGOOS(t, "linux")
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	config := filepath.Join(tmp, "config")
	mockDir := filepath.Join(tmp, "mockbin")
	logPath := filepath.Join(tmp, "systemctl-calls.log")
	for _, d := range []string{home, config, mockDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeMockSystemctl(t, mockDir, logPath)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("PATH", mockDir+":"+os.Getenv("PATH"))
	t.Setenv("http_proxy", "http://proxy.example.com:3128")

	if err := cliService([]string{"sync-env", "--service", "hub", "--no-restart"}); err != nil {
		t.Fatalf("cliService sync-env failed: %v", err)
	}
	dropin := filepath.Join(config, "systemd", "user", "calico-hub.service.d", proxyDropinName)
	body, err := os.ReadFile(dropin)
	if err != nil {
		t.Fatalf("drop-in not written via cliService: %v", err)
	}
	if !strings.Contains(string(body), `Environment="http_proxy=http://proxy.example.com:3128"`) {
		t.Fatalf("cliService drop-in missing captured proxy:\n%s", body)
	}
	if log := readMockLog(t, logPath); log != "" {
		t.Fatalf("--no-restart explicit target must not call systemctl, got:\n%s", log)
	}
}

// TestCLIServiceSyncEnvNoRestartAndNoProxy covers the --no-restart write-only
// path (no systemctl calls for an explicit target) and the no-proxy no-op.
func TestCLIServiceSyncEnvNoRestartAndNoProxy(t *testing.T) {
	setServiceGOOS(t, "linux")
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	config := filepath.Join(tmp, "config")
	mockDir := filepath.Join(tmp, "mockbin")
	logPath := filepath.Join(tmp, "systemctl-calls.log")
	for _, d := range []string{home, config, mockDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeMockSystemctl(t, mockDir, logPath)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("PATH", mockDir+":"+os.Getenv("PATH"))

	// No proxy in the environment: friendly no-op, no files, no calls.
	out := &strings.Builder{}
	if err := runServiceSyncEnv(serviceSyncOptions{Target: "hub"}, []string{"PATH=/usr/bin"}, out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "没有检测到") {
		t.Fatalf("expected no-proxy guidance, got:\n%s", out.String())
	}
	if _, err := os.Stat(filepath.Join(config, "systemd", "user", "calico-hub.service.d", proxyDropinName)); !os.IsNotExist(err) {
		t.Fatalf("no drop-in should be written without proxy, stat err=%v", err)
	}
	if log := readMockLog(t, logPath); log != "" {
		t.Fatalf("no systemctl calls expected without proxy, got:\n%s", log)
	}

	// --no-restart with proxy: drop-in written but zero systemctl calls
	// (explicit target skips detection; NoRestart skips reload).
	out2 := &strings.Builder{}
	err := runServiceSyncEnv(serviceSyncOptions{Target: "hub", NoRestart: true},
		[]string{"http_proxy=http://proxy.example.com:3128"}, out2)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out2.String(), "--no-restart") {
		t.Fatalf("output should mention restart skipped:\n%s", out2.String())
	}
	dropin := filepath.Join(config, "systemd", "user", "calico-hub.service.d", proxyDropinName)
	if _, err := os.Stat(dropin); err != nil {
		t.Fatalf("drop-in should be written: %v", err)
	}
	if log := readMockLog(t, logPath); log != "" {
		t.Fatalf("--no-restart must not invoke systemctl, got:\n%s", log)
	}

	// --dry-run prints the rendered config but writes nothing.
	dry := &strings.Builder{}
	err = runServiceSyncEnv(serviceSyncOptions{Target: "hub", DryRun: true},
		[]string{"http_proxy=http://proxy.example.com:3128"}, dry)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dry.String(), "[dry-run]") || !strings.Contains(dry.String(), "proxy.example.com:3128") {
		t.Fatalf("dry-run should print rendered config with values:\n%s", dry.String())
	}
	// Remove the real drop-in first to prove dry-run does not create it.
	if err := os.Remove(dropin); err != nil {
		t.Fatal(err)
	}
	dry2 := &strings.Builder{}
	if err := runServiceSyncEnv(serviceSyncOptions{Target: "hub", DryRun: true},
		[]string{"http_proxy=http://proxy.example.com:3128"}, dry2); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dropin); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not write the drop-in, stat err=%v", err)
	}
}

// TestCLIServiceSyncEnvDarwin exercises the plist merge + launchd reload path
// with a mocked launchctl (stateful bootout/print/bootstrap) and GOOS forced
// to darwin.
func TestCLIServiceSyncEnvDarwin(t *testing.T) {
	setServiceGOOS(t, "darwin")

	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	mockDir := filepath.Join(tmp, "mockbin")
	stateDir := filepath.Join(tmp, "launchd-state")
	agentDir := filepath.Join(home, "Library", "LaunchAgents")
	for _, d := range []string{home, mockDir, stateDir, agentDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	plistPath := filepath.Join(agentDir, "com.calico.hub.plist")
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>com.calico.hub</string>
  <key>EnvironmentVariables</key>
  <dict><key>PATH</key><string>/usr/local/bin:/usr/bin:/bin</string><key>CALICO_CUSTOM</key><string>keep-me</string></dict>
  <key>RunAtLoad</key><true/>
</dict>
</plist>`
	if err := os.WriteFile(plistPath, []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	launchctlMock := "#!/bin/sh\n" +
		"state=" + shellQuote(stateDir) + "\n" +
		`echo "$*" >> "$state/calls.log"` + "\n" +
		`case "$1" in` + "\n" +
		`  bootout) touch "$state/gone" ;;` + "\n" +
		`  print) [ -f "$state/gone" ] && exit 1 || exit 0 ;;` + "\n" +
		`  bootstrap) rm -f "$state/gone" ;;` + "\n" +
		`esac` + "\n" +
		"exit 0\n"
	if err := writeExecFile(filepath.Join(mockDir, "launchctl"), []byte(launchctlMock), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", mockDir+":"+os.Getenv("PATH"))

	env := []string{
		"http_proxy=http://proxy.example.com:3128",
		"HTTPS_PROXY=http://proxy.example.com:8080",
		"NO_PROXY=example.com",
	}
	out := &strings.Builder{}
	if err := runServiceSyncEnv(serviceSyncOptions{Target: "hub"}, env, out); err != nil {
		t.Fatalf("darwin sync failed: %v\noutput:\n%s", err, out.String())
	}
	merged, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(merged)
	for _, want := range []string{
		`<key>PATH</key><string>/usr/local/bin:/usr/bin:/bin</string>`,
		`<key>CALICO_CUSTOM</key><string>keep-me</string>`,
		`<key>http_proxy</key><string>http://proxy.example.com:3128</string>`,
		`<key>HTTPS_PROXY</key><string>http://proxy.example.com:8080</string>`,
		`<key>no_proxy</key><string>example.com,127.0.0.1,localhost,::1</string>`,
		`<key>NO_PROXY</key><string>example.com,127.0.0.1,localhost,::1</string>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("merged plist missing %q:\n%s", want, got)
		}
	}
	calls := readMockLog(t, filepath.Join(stateDir, "calls.log"))
	if !strings.Contains(calls, "bootout gui/") || !strings.Contains(calls, "bootstrap gui/") {
		t.Errorf("expected bootout + bootstrap reload calls, log:\n%s", calls)
	}

	// Rerun with changed proxy: values refresh, keys stay single.
	env2 := []string{"http_proxy=http://proxy2.example.com:3128", "no_proxy=other.example"}
	if err := runServiceSyncEnv(serviceSyncOptions{Target: "hub"}, env2, &strings.Builder{}); err != nil {
		t.Fatalf("second darwin sync failed: %v", err)
	}
	merged2, _ := os.ReadFile(plistPath)
	got2 := string(merged2)
	if strings.Contains(got2, "proxy.example.com") {
		t.Errorf("old values must be replaced:\n%s", got2)
	}
	for _, key := range []string{"http_proxy", "no_proxy", "NO_PROXY", "PATH", "CALICO_CUSTOM"} {
		if n := strings.Count(got2, "<key>"+key+"</key>"); n != 1 {
			t.Errorf("key %q count after rerun = %d, want 1", key, n)
		}
	}
}

// TestCLIServiceCommandDispatch checks the thin cliService wrapper: help and
// unknown subcommand handling, plus flag parsing through the map entry.
func TestCLIServiceCommandDispatch(t *testing.T) {
	if err := cliService([]string{"help"}); err != nil {
		t.Errorf("service help returned error: %v", err)
	}
	if err := cliService([]string{"bogus"}); err == nil {
		t.Error("unknown subcommand must error")
	}
	if err := cliService([]string{"sync-env", "--bad-flag"}); err == nil {
		t.Error("unknown flag must error")
	}
	// Registered in the global command map used by Main.
	if _, ok := cliCommands["service"]; !ok {
		t.Error("cliCommands must register \"service\"")
	}
}

func TestCLIServiceSyncEnvDarwinNarrowsLegacyWorkingDirectory(t *testing.T) {
	oldGOOS := serviceGOOS
	serviceGOOS = "darwin"
	t.Cleanup(func() { serviceGOOS = oldGOOS })

	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	agentDir := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	plistPath := filepath.Join(agentDir, "com.calico.hub.plist")
	legacy := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
  <key>Label</key><string>com.calico.hub</string>
  <key>EnvironmentVariables</key>
  <dict><key>PATH</key><string>/usr/local/bin:/usr/bin:/bin</string></dict>
  <key>WorkingDirectory</key><string>` + home + `</string>
</dict>
</plist>`
	if err := os.WriteFile(plistPath, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	env := []string{"http_proxy=http://proxy.example.com:3128"}

	// Dry-run reports narrowing without writing plist or creating ~/.calico.
	dry := &strings.Builder{}
	if err := runServiceSyncEnv(serviceSyncOptions{Target: "hub", DryRun: true}, env, dry); err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	if !strings.Contains(dry.String(), "收窄 WorkingDirectory") {
		t.Fatalf("dry-run output missing WorkingDirectory note:\n%s", dry.String())
	}
	if raw, _ := os.ReadFile(plistPath); string(raw) != legacy {
		t.Fatalf("dry-run modified plist:\n%s", string(raw))
	}

	// Real sync (--no-restart) narrows WorkingDirectory and creates ~/.calico.
	out := &strings.Builder{}
	if err := runServiceSyncEnv(serviceSyncOptions{Target: "hub", NoRestart: true}, env, out); err != nil {
		t.Fatalf("sync failed: %v", err)
	}
	wantDir := filepath.Join(home, ".calico")
	gotBytes, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(gotBytes), "<key>WorkingDirectory</key><string>"+wantDir+"</string>") {
		t.Fatalf("expected WorkingDirectory narrowed to %s:\n%s", wantDir, string(gotBytes))
	}
	if fi, err := os.Stat(wantDir); err != nil || !fi.IsDir() {
		t.Fatalf("expected %s to exist, err=%v", wantDir, err)
	}
}

func TestCLIServiceSyncEnvClearFlagDarwin(t *testing.T) {
	oldGOOS := serviceGOOS
	serviceGOOS = "darwin"
	t.Cleanup(func() { serviceGOOS = oldGOOS })

	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	mockDir := filepath.Join(tmp, "mockbin")
	stateDir := filepath.Join(tmp, "launchd-state")
	agentDir := filepath.Join(home, "Library", "LaunchAgents")
	for _, d := range []string{home, mockDir, stateDir, agentDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	launchctlMock := "#!/bin/sh\n" +
		"state=" + shellQuote(stateDir) + "\n" +
		`echo "$*" >> "$state/calls.log"` + "\n" +
		`case "$1" in` + "\n" +
		`  bootout) touch "$state/gone" ;;` + "\n" +
		`  print) [ -f "$state/gone" ] && exit 1 || exit 0 ;;` + "\n" +
		`  bootstrap) rm -f "$state/gone" ;;` + "\n" +
		`esac` + "\n" +
		"exit 0\n"
	if err := writeExecFile(filepath.Join(mockDir, "launchctl"), []byte(launchctlMock), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", mockDir+":"+os.Getenv("PATH"))

	plistPath := filepath.Join(agentDir, "com.calico.hub.plist")
	stalePlist := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
  <key>Label</key><string>com.calico.hub</string>
  <key>EnvironmentVariables</key>
  <dict>
    <!-- keep comment even if it mentions HTTP_PROXY -->
    <key>PATH</key><string>/usr/local/bin:/usr/bin:/bin</string>
    <key>CALICO_CUSTOM</key><string>keep-me</string>
    <key>DEBUG_FLAG</key><true/>
    <key>http_proxy</key><string>http://127.0.0.1:7890</string>
    <key>HTTP_PROXY</key><string>http://127.0.0.1:7890</string>
    <key>https_proxy</key><string>http://127.0.0.1:7890</string>
    <key>HTTPS_PROXY</key><string>http://127.0.0.1:7890</string>
    <key>all_proxy</key><string>socks5://127.0.0.1:7891</string>
    <key>ALL_PROXY</key><string>socks5://127.0.0.1:7891</string>
    <key>no_proxy</key><string>127.0.0.1,localhost,::1</string>
    <key>NO_PROXY</key><string>127.0.0.1,localhost,::1</string>
  </dict>
  <key>RunAtLoad</key><true/>
</dict>
</plist>`
	if err := os.WriteFile(plistPath, []byte(stalePlist), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1) Without --clear and empty shell proxy -> conservative no-op (never deletes proxy or restarts without consent).
	outNoop := &strings.Builder{}
	if err := runServiceSyncEnv(serviceSyncOptions{Target: "hub"}, []string{"PATH=/usr/bin"}, outNoop); err != nil {
		t.Fatalf("no-clear empty env failed: %v", err)
	}
	if !strings.Contains(outNoop.String(), "未修改任何服务配置") || !strings.Contains(outNoop.String(), "--clear") {
		t.Fatalf("expected conservative no-op message with --clear hint, got:\n%s", outNoop.String())
	}
	if got, _ := os.ReadFile(plistPath); string(got) != stalePlist {
		t.Fatalf("without --clear, plist must remain byte-identical")
	}
	if calls := readMockLog(t, filepath.Join(stateDir, "calls.log")); calls != "" {
		t.Fatalf("without --clear, launchctl must not be called, got:\n%s", calls)
	}

	// 2) Explicit --clear --dry-run reports cleanup without mutating plist or calling launchctl.
	dry := &strings.Builder{}
	if err := runServiceSyncEnv(serviceSyncOptions{Target: "hub", Clear: true, DryRun: true}, []string{"PATH=/usr/bin"}, dry); err != nil {
		t.Fatalf("--clear --dry-run failed: %v", err)
	}
	if !strings.Contains(dry.String(), "[dry-run]") {
		t.Fatalf("expected [dry-run] output, got:\n%s", dry.String())
	}
	if afterDry, _ := os.ReadFile(plistPath); string(afterDry) != stalePlist {
		t.Fatalf("--clear --dry-run must not mutate plist")
	}

	// 3) Explicit --clear removes all 8 managed proxy keys, preserves comments + non-string + custom keys, and reloads launchd.
	outClear := &strings.Builder{}
	if err := runServiceSyncEnv(serviceSyncOptions{Target: "hub", Clear: true}, []string{"PATH=/usr/bin"}, outClear); err != nil {
		t.Fatalf("darwin --clear failed: %v\n%s", err, outClear.String())
	}
	gotClean, _ := os.ReadFile(plistPath)
	sClean := string(gotClean)
	for _, k := range proxyEnvNames {
		if strings.Contains(sClean, "<key>"+k+"</key>") {
			t.Errorf("managed proxy key %q survived --clear:\n%s", k, sClean)
		}
	}
	for _, keep := range []string{
		`<!-- keep comment even if it mentions HTTP_PROXY -->`,
		`<key>PATH</key><string>/usr/local/bin:/usr/bin:/bin</string>`,
		`<key>CALICO_CUSTOM</key><string>keep-me</string>`,
		`<key>DEBUG_FLAG</key><true/>`,
	} {
		if !strings.Contains(sClean, keep) {
			t.Errorf("non-proxy item %q lost during --clear:\n%s", keep, sClean)
		}
	}
	calls := readMockLog(t, filepath.Join(stateDir, "calls.log"))
	if !strings.Contains(calls, "bootout gui/") || !strings.Contains(calls, "bootstrap gui/") {
		t.Fatalf("expected launchctl bootout+bootstrap reload after --clear, got:\n%s", calls)
	}

	// 4) Second --clear on clean plist is idempotent with 0 launchctl calls.
	_ = os.Remove(filepath.Join(stateDir, "calls.log"))
	outIdem := &strings.Builder{}
	if err := runServiceSyncEnv(serviceSyncOptions{Target: "hub", Clear: true}, []string{"PATH=/usr/bin"}, outIdem); err != nil {
		t.Fatalf("idempotent --clear failed: %v", err)
	}
	if !strings.Contains(outIdem.String(), "无需清理") {
		t.Fatalf("expected idempotent no-op on clean plist, got:\n%s", outIdem.String())
	}
	if calls2 := readMockLog(t, filepath.Join(stateDir, "calls.log")); calls2 != "" {
		t.Fatalf("idempotent --clear must not invoke launchctl, got:\n%s", calls2)
	}
}

func TestCLIServiceSyncEnvClearFlagLinux(t *testing.T) {
	setServiceGOOS(t, "linux")
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	config := filepath.Join(tmp, "config")
	mockDir := filepath.Join(tmp, "mockbin")
	logPath := filepath.Join(tmp, "systemctl-calls.log")
	unitDir := filepath.Join(config, "systemd", "user")
	dropinDir := filepath.Join(unitDir, "calico-hub.service.d")
	for _, d := range []string{home, config, mockDir, unitDir, dropinDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeMockSystemctl(t, mockDir, logPath)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("PATH", mockDir+":"+os.Getenv("PATH"))

	unitFile := filepath.Join(unitDir, "calico-hub.service")
	dropinFile := filepath.Join(dropinDir, proxyDropinName)
	mainUnit := `[Unit]
Description=Calico hub

[Service]
ExecStart="/usr/local/bin/calico" "serve"
Environment="CALICO_CUSTOM=keep-me"
Restart=always
`
	dropinBody := renderSystemdProxyDropin([]envKV{{Key: "HTTPS_PROXY", Value: "http://127.0.0.1:7890"}})
	if err := os.WriteFile(unitFile, []byte(mainUnit), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dropinFile, []byte(dropinBody), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1) Without --clear and empty proxy env -> conservative no-op (drop-in untouched, 0 systemctl calls).
	outNoop := &strings.Builder{}
	if err := runServiceSyncEnv(serviceSyncOptions{Target: "hub"}, []string{"PATH=/usr/bin"}, outNoop); err != nil {
		t.Fatalf("no-clear empty env failed: %v", err)
	}
	if _, err := os.Stat(dropinFile); err != nil {
		t.Fatalf("without --clear, drop-in must remain intact: %v", err)
	}
	if calls := readMockLog(t, logPath); calls != "" {
		t.Fatalf("without --clear, systemctl must not be invoked, got:\n%s", calls)
	}

	// 2) Explicit --clear removes ONLY the managed drop-in, never modifies main .service unit, and reloads systemctl.
	outClear := &strings.Builder{}
	if err := runServiceSyncEnv(serviceSyncOptions{Target: "auto", Clear: true}, []string{"PATH=/usr/bin"}, outClear); err != nil {
		t.Fatalf("linux --clear failed: %v\n%s", err, outClear.String())
	}
	if _, err := os.Stat(dropinFile); !os.IsNotExist(err) {
		t.Fatalf("drop-in must be removed by --clear, stat err=%v", err)
	}
	if gotUnit, _ := os.ReadFile(unitFile); string(gotUnit) != mainUnit {
		t.Fatalf("main .service unit must NEVER be modified by sync-env --clear")
	}
	calls := readMockLog(t, logPath)
	if !strings.Contains(calls, "--user daemon-reload") || !strings.Contains(calls, "--user restart calico-hub") {
		t.Fatalf("expected daemon-reload and restart after --clear, got:\n%s", calls)
	}

	// 3) Second --clear with no drop-in is idempotent with 0 systemctl restart calls.
	_ = os.Remove(logPath)
	outIdem := &strings.Builder{}
	if err := runServiceSyncEnv(serviceSyncOptions{Target: "hub", Clear: true}, []string{"PATH=/usr/bin"}, outIdem); err != nil {
		t.Fatalf("idempotent linux --clear failed: %v", err)
	}
	if !strings.Contains(outIdem.String(), "无需清理") {
		t.Fatalf("expected idempotent no-op, got:\n%s", outIdem.String())
	}
	if calls2 := readMockLog(t, logPath); calls2 != "" {
		t.Fatalf("idempotent --clear must not invoke systemctl, got:\n%s", calls2)
	}
}
