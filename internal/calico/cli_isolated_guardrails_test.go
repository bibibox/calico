package calico

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIsolatedSocketAndTmuxEnv(t *testing.T) {
	calicoHome := t.TempDir()
	hostSock := "/home/demo/.config/herdr/herdr.sock"
	explicitSock := filepath.Join(t.TempDir(), "custom.sock")

	if got, want := resolveIsolatedSocket(calicoHome, true, false, hostSock), filepath.Join(calicoHome, "herdr.sock"); got != want {
		t.Fatalf("isolated default socket = %q, want %q", got, want)
	}
	if got := resolveIsolatedSocket(calicoHome, true, true, explicitSock); got != explicitSock {
		t.Fatalf("isolated explicit -socket = %q, want %q", got, explicitSock)
	}
	if got := resolveIsolatedSocket(calicoHome, false, false, hostSock); got != hostSock {
		t.Fatalf("non-isolated socket = %q, want %q", got, hostSock)
	}

	t.Setenv("TMUX", "/tmp/tmux-1000/default,1234,0")
	t.Setenv("TMUX_PANE", "%9")
	t.Setenv("TMUX_TMPDIR", "/tmp/host-tmux")

	tmuxDir := applyIsolatedTmuxEnv(calicoHome)
	wantTmuxDir := filepath.Join(calicoHome, "tmux")
	if tmuxDir != wantTmuxDir {
		t.Fatalf("applyIsolatedTmuxEnv = %q, want %q", tmuxDir, wantTmuxDir)
	}
	if _, ok := os.LookupEnv("TMUX"); ok {
		t.Fatalf("expected TMUX to be unset in isolated mode")
	}
	if _, ok := os.LookupEnv("TMUX_PANE"); ok {
		t.Fatalf("expected TMUX_PANE to be unset in isolated mode")
	}
	if got := os.Getenv("TMUX_TMPDIR"); got != wantTmuxDir {
		t.Fatalf("TMUX_TMPDIR = %q, want %q", got, wantTmuxDir)
	}
	if st, err := os.Stat(wantTmuxDir); err != nil || !st.IsDir() {
		t.Fatalf("expected isolated TMUX_TMPDIR %q to exist as directory, err=%v", wantTmuxDir, err)
	}

	// Verify relative path and whitespace-only CALICO_HOME handling.
	t.Setenv("CALICO_HOME", "  ./tmp-iso-rel  ")
	wantRelAbs, err := filepath.Abs("./tmp-iso-rel")
	if err != nil {
		t.Fatal(err)
	}
	if got := calicoDir(); got != wantRelAbs {
		t.Fatalf("calicoDir(relative) = %q, want %q", got, wantRelAbs)
	}
	if got := resolveIsolatedSocket("  ./tmp-iso-rel  ", true, false, hostSock); got != filepath.Join(wantRelAbs, "herdr.sock") {
		t.Fatalf("resolveIsolatedSocket(relative) = %q, want %q", got, filepath.Join(wantRelAbs, "herdr.sock"))
	}
	if got := isolatedTmuxDir("  ./tmp-iso-rel  "); got != filepath.Join(wantRelAbs, "tmux") {
		t.Fatalf("isolatedTmuxDir(relative) = %q, want %q", got, filepath.Join(wantRelAbs, "tmux"))
	}
	t.Setenv("CALICO_HOME", "   ")
	if got := resolveIsolatedSocket("   ", true, false, hostSock); got == hostSock {
		t.Fatalf("resolveIsolatedSocket(whitespace) must not fall back to host socket %q", hostSock)
	}
	if got := isolatedTmuxDir("   "); got != "" {
		t.Fatalf("isolatedTmuxDir(whitespace) = %q, want empty", got)
	}

	// Verify child env builder strips inherited host tmux vars and prefers CALICO_HOME/tmux
	// even when -socket points to a shared directory like /tmp/my.sock.
	t.Setenv("CALICO_HOME", calicoHome)
	t.Setenv("TMUX", "/tmp/tmux-1000/default,5678,1")
	t.Setenv("TMUX_PANE", "%42")
	t.Setenv("TMUX_TMPDIR", "/tmp/other-tmux")
	sharedSock := filepath.Join(os.TempDir(), "calico-test-explicit.sock")
	childEnv := buildIsolatedHerdrChildEnv(calicoHome, sharedSock, "")
	envMap := make(map[string]string, len(childEnv))
	for _, kv := range childEnv {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			envMap[k] = v
		}
	}
	if _, ok := envMap["TMUX"]; ok {
		t.Fatalf("expected child env TMUX stripped, got %q", envMap["TMUX"])
	}
	if _, ok := envMap["TMUX_PANE"]; ok {
		t.Fatalf("expected child env TMUX_PANE stripped, got %q", envMap["TMUX_PANE"])
	}
	if envMap["HERDR_SOCKET_PATH"] != sharedSock {
		t.Fatalf("child env HERDR_SOCKET_PATH = %q, want %q", envMap["HERDR_SOCKET_PATH"], sharedSock)
	}
	if envMap["TMUX_TMPDIR"] != wantTmuxDir {
		t.Fatalf("child env TMUX_TMPDIR = %q, want %q (must not derive from shared socket dir)", envMap["TMUX_TMPDIR"], wantTmuxDir)
	}

	// When CALICO_HOME is unset, preserve an already-isolated TMUX_TMPDIR rather than deriving from socket dir.
	t.Setenv("CALICO_HOME", "")
	isoTmux := filepath.Join(t.TempDir(), "iso-tmux")
	t.Setenv("TMUX_TMPDIR", isoTmux)
	childEnvNoHome := buildIsolatedHerdrChildEnv(calicoHome, sharedSock, "")
	envMapNoHome := make(map[string]string, len(childEnvNoHome))
	for _, kv := range childEnvNoHome {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			envMapNoHome[k] = v
		}
	}
	if envMapNoHome["TMUX_TMPDIR"] != isoTmux {
		t.Fatalf("child env TMUX_TMPDIR (no CALICO_HOME) = %q, want %q", envMapNoHome["TMUX_TMPDIR"], isoTmux)
	}
}

func TestParseReportProbeGuard(t *testing.T) {
	blocked := []string{"test", "TEST", "  ping  ", "hello", "hi", "ok", "okay", "testing", "ping!", "test."}
	for _, msg := range blocked {
		if _, err := parseReport([]string{msg}, nil, true); err == nil {
			t.Errorf("parseReport(%q) expected rejection without --force", msg)
		} else if !strings.Contains(err.Error(), "--force") {
			t.Errorf("parseReport(%q) error %q should mention --force", msg, err.Error())
		}
	}

	// --force allows explicit bypass (both leading and trailing).
	bLead, err := parseReport([]string{"--force", "ping"}, nil, true)
	if err != nil || bLead["text"] != "ping" {
		t.Fatalf("parseReport(--force ping) = (%+v, %v), want text=ping", bLead, err)
	}
	bTrail, err := parseReport([]string{"test", "--force"}, nil, true)
	if err != nil || bTrail["text"] != "test" {
		t.Fatalf("parseReport(test --force) = (%+v, %v), want text=test", bTrail, err)
	}

	// Normal short messages pass without --force.
	allowed := []string{"Done", "PASS", "LGTM", "All passed", "OK, deployed v1.2", "Fixed bug #12", "ping check failed on node A"}
	for _, msg := range allowed {
		body, err := parseReport([]string{msg}, nil, true)
		if err != nil {
			t.Errorf("parseReport(%q) unexpectedly rejected: %v", msg, err)
		}
		if body["text"] != msg {
			t.Errorf("parseReport(%q) text = %q, want %q", msg, body["text"], msg)
		}
	}

	// Guard also applies when read from stdin pipe.
	if _, err := parseReport(nil, strings.NewReader("  ping\n"), false); err == nil {
		t.Fatalf("expected stdin probe placeholder to be rejected without --force")
	}
	bStdin, err := parseReport([]string{"--force"}, strings.NewReader("ping"), false)
	if err != nil || bStdin["text"] != "ping" {
		t.Fatalf("parseReport(--force stdin) = (%+v, %v), want text=ping", bStdin, err)
	}
}

func TestParseTimerAddDoubleDash(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantSpec string
		wantText string
		wantErr  bool
	}{
		{
			name:     "spec followed by double dash",
			args:     []string{"every 2h", "--", "reminder text"},
			wantSpec: "every 2h",
			wantText: "reminder text",
		},
		{
			name:     "flag plus spec followed by double dash",
			args:     []string{"--topic", "CI", "daily 09:00", "--", "check build"},
			wantSpec: "daily 09:00",
			wantText: "check build",
		},
		{
			name:     "in alias followed by double dash",
			args:     []string{"--in", "30m", "--", "ping team"},
			wantSpec: "in 30m",
			wantText: "ping team",
		},
		{
			name:     "every alias followed by double dash",
			args:     []string{"--every", "1h", "--", "--flag-like reminder"},
			wantSpec: "every 1h",
			wantText: "--flag-like reminder",
		},
		{
			name:     "legacy without double dash",
			args:     []string{"every 2h", "reminder text"},
			wantSpec: "every 2h",
			wantText: "reminder text",
		},
		{
			name:     "double dash inside text after terminator",
			args:     []string{"every 2h", "--", "run", "--", "dry-run"},
			wantSpec: "every 2h",
			wantText: "run -- dry-run",
		},
		{
			name:     "double dash inside text without terminator",
			args:     []string{"every 2h", "check", "--", "dry-run"},
			wantSpec: "every 2h",
			wantText: "check -- dry-run",
		},
		{
			name:    "bare trailing double dash with empty text",
			args:    []string{"every 2h", "--"},
			wantErr: true,
		},
		{
			name:     "in alias with terminator before literal double dash and word",
			args:     []string{"--in", "5m", "--", "--", "foo"},
			wantSpec: "in 5m",
			wantText: "-- foo",
		},
		{
			name:     "in alias with terminator before bare literal double dash",
			args:     []string{"--in", "5m", "--", "--"},
			wantSpec: "in 5m",
			wantText: "--",
		},
		{
			name:     "every alias with terminator before literal double dash",
			args:     []string{"--every", "1h", "--", "--", "check"},
			wantSpec: "every 1h",
			wantText: "-- check",
		},
		{
			name:     "terminator before spec preserves double dash inside text",
			args:     []string{"--", "every 2h", "--", "foo"},
			wantSpec: "every 2h",
			wantText: "-- foo",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseTimerAdd(tc.args)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for args=%v, got %+v", tc.args, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseTimerAdd(%v) failed: %v", tc.args, err)
			}
			if got["spec"] != tc.wantSpec || got["text"] != tc.wantText {
				t.Fatalf("parseTimerAdd(%v) = (spec=%q, text=%q), want (%q, %q)", tc.args, got["spec"], got["text"], tc.wantSpec, tc.wantText)
			}
		})
	}
}

func TestPluginPreviewCleanupAndStaleSweep(t *testing.T) {
	base := t.TempDir()
	now := time.Now()

	staleDir := filepath.Join(base, localPluginPreviewDirPrefix+"stale")
	freshDir := filepath.Join(base, localPluginPreviewDirPrefix+"fresh")
	otherDir := filepath.Join(base, "unrelated-dir")
	staleLink := filepath.Join(base, localPluginPreviewDirPrefix+"symlink")
	for _, d := range []string{staleDir, freshDir, otherDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	oldTime := now.Add(-localPluginPreviewStaleTTL - time.Minute)
	if err := os.Chtimes(staleDir, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(otherDir, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(otherDir, staleLink); err != nil {
		t.Fatal(err)
	}

	removed := cleanupStalePluginPreviewDirs(base, localPluginPreviewStaleTTL, now)
	if removed != 1 {
		t.Fatalf("cleanupStalePluginPreviewDirs removed %d, want 1", removed)
	}
	if _, err := os.Stat(staleDir); !os.IsNotExist(err) {
		t.Fatalf("expected stale dir %q to be removed, err=%v", staleDir, err)
	}
	if _, err := os.Stat(freshDir); err != nil {
		t.Fatalf("expected fresh dir %q to be kept, err=%v", freshDir, err)
	}
	if _, err := os.Stat(otherDir); err != nil {
		t.Fatalf("expected unrelated dir %q to be kept, err=%v", otherDir, err)
	}
	if _, err := os.Lstat(staleLink); err != nil {
		t.Fatalf("expected symlink %q to be untouched, err=%v", staleLink, err)
	}

	// Verify Stop cleans up all active preview temp dirs held by the manager.
	pvDir := filepath.Join(base, localPluginPreviewDirPrefix+"pending")
	bpvDir := filepath.Join(base, localPluginPreviewDirPrefix+"batch")
	if err := os.MkdirAll(pvDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bpvDir, 0o700); err != nil {
		t.Fatal(err)
	}
	mgr := &LocalPluginManager{
		previews: map[string]*pendingPluginPreview{
			"t1": {token: "t1", tempDir: pvDir, createdAt: now},
		},
		batchPreviews: map[string]*pendingBatchUpdatePreview{
			"b1": {
				token:     "b1",
				createdAt: now,
				sources: map[string]*stagedSourceResult{
					"s1": {tempDir: bpvDir},
				},
			},
		},
	}
	mgr.Stop(time.Second)
	if _, err := os.Stat(pvDir); !os.IsNotExist(err) {
		t.Fatalf("expected Stop to clean up preview tempDir %q, err=%v", pvDir, err)
	}
	if _, err := os.Stat(bpvDir); !os.IsNotExist(err) {
		t.Fatalf("expected Stop to clean up batch preview tempDir %q, err=%v", bpvDir, err)
	}
	if !mgr.stopped {
		t.Fatalf("expected mgr.stopped to be true after Stop")
	}

	// Verify createPreviewDetailed refuses to insert into previews after Stop.
	srcDir := filepath.Join(base, "local-src")
	if err := os.MkdirAll(srcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	manifest := `{"schema_version":2,"id":"demo-stopped","name":"Demo","description":"d","kind":"service","version":"1.0.0","status_cmd":["true"]}`
	if err := os.WriteFile(filepath.Join(srcDir, "plugin.json"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := mgr.createPreviewDetailed(t.Context(), srcDir, "", "", ""); err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Fatalf("expected createPreviewDetailed after Stop to return stopped error, got %v", err)
	}
	if len(mgr.previews) != 0 {
		t.Fatalf("expected mgr.previews to remain empty after Stop, got %d", len(mgr.previews))
	}
}
