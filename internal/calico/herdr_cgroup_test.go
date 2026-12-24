package calico

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func stubHerdrLaunchHooks(t *testing.T) {
	t.Helper()
	origGOOS := herdrGOOS
	origLookPath := herdrLookPath
	origReachable := herdrSystemdUserReachable
	origMemAvail := herdrSystemdUserMemoryAvailable
	origOOMPolicy := herdrSystemdScopeOOMPolicySupported
	origMemTotal := herdrMemTotalBytes
	origGetenv := herdrGetenv
	origCgroupRoot := herdrCgroupRoot
	origProcSelfCgroup := herdrProcSelfCgroupPath
	origProcMeminfo := herdrProcMeminfoPath
	origGetUID := herdrGetUID
	origHomeDir := herdrUserHomeDir
	origFindBin := herdrFindBin
	origStartCmd := herdrStartCmd
	origWaitCmd := herdrWaitCmd
	origProbeTimeout := herdrSystemdProbeTimeout
	origFallbackWindow := herdrSystemdFallbackWindow
	origStarted := herdrStarted.Load()
	herdrStarted.Store(0)
	// Default to hermetic stubs so tests never depend on host cgroup or env state.
	herdrSystemdUserMemoryAvailable = func() bool { return false }
	herdrSystemdScopeOOMPolicySupported = func() bool { return true }
	herdrMemTotalBytes = func() (uint64, bool) { return 0, false }
	herdrGetenv = func(string) string { return "" }

	t.Cleanup(func() {
		herdrGOOS = origGOOS
		herdrLookPath = origLookPath
		herdrSystemdUserReachable = origReachable
		herdrSystemdUserMemoryAvailable = origMemAvail
		herdrSystemdScopeOOMPolicySupported = origOOMPolicy
		herdrMemTotalBytes = origMemTotal
		herdrGetenv = origGetenv
		herdrCgroupRoot = origCgroupRoot
		herdrProcSelfCgroupPath = origProcSelfCgroup
		herdrProcMeminfoPath = origProcMeminfo
		herdrGetUID = origGetUID
		herdrUserHomeDir = origHomeDir
		herdrFindBin = origFindBin
		herdrStartCmd = origStartCmd
		herdrWaitCmd = origWaitCmd
		herdrSystemdProbeTimeout = origProbeTimeout
		herdrSystemdFallbackWindow = origFallbackWindow
		herdrStarted.Store(origStarted)
	})
}

func TestBuildHerdrServerCmd(t *testing.T) {
	home := t.TempDir()
	bin := "/usr/local/bin/herdr"

	t.Run("direct_setsid", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		herdrGOOS = "linux" // macOS starts it in ~/.calico (below)
		cmd := buildHerdrServerCmd(bin, home, "")
		wantArgs := []string{bin, "server"}
		if !reflect.DeepEqual(cmd.Args, wantArgs) {
			t.Fatalf("Args = %v, want %v", cmd.Args, wantArgs)
		}
		if cmd.Dir != home {
			t.Fatalf("Dir = %q, want %q", cmd.Dir, home)
		}
		if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setsid {
			t.Fatalf("expected SysProcAttr.Setsid=true, got %+v", cmd.SysProcAttr)
		}
		if cmd.Stdin != nil || cmd.Stdout != nil || cmd.Stderr != nil {
			t.Fatalf("expected nil stdio (devnull), got stdin=%v stdout=%v stderr=%v", cmd.Stdin, cmd.Stdout, cmd.Stderr)
		}
	})

	t.Run("systemd_user_scope_without_memory_controller", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		herdrGOOS = "linux"
		herdrSystemdUserMemoryAvailable = func() bool { return false }
		herdrMemTotalBytes = func() (uint64, bool) { return 256 * herdrGiB, true }
		cmd := buildHerdrServerCmd(bin, home, "/usr/bin/systemd-run")
		wantArgs := []string{
			"/usr/bin/systemd-run",
			"--user", "--scope", "--collect", "--quiet",
			"--description=herdr server",
			"--",
			bin, "server",
		}
		if !reflect.DeepEqual(cmd.Args, wantArgs) {
			t.Fatalf("Args = %v, want %v", cmd.Args, wantArgs)
		}
		if cmd.Dir != home {
			t.Fatalf("Dir = %q, want %q", cmd.Dir, home)
		}
		if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setsid {
			t.Fatalf("expected SysProcAttr.Setsid=true, got %+v", cmd.SysProcAttr)
		}
		if cmd.Stdin != nil || cmd.Stdout != nil || cmd.Stderr != nil {
			t.Fatalf("expected nil stdio (devnull), got stdin=%v stdout=%v stderr=%v", cmd.Stdin, cmd.Stdout, cmd.Stderr)
		}
	})

	t.Run("systemd_user_scope_with_memory_controller_auto_256g", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		herdrGOOS = "linux"
		herdrSystemdUserMemoryAvailable = func() bool { return true }
		herdrSystemdScopeOOMPolicySupported = func() bool { return true }
		herdrMemTotalBytes = func() (uint64, bool) { return 256 * herdrGiB, true }
		cmd := buildHerdrServerCmd(bin, home, "/usr/bin/systemd-run")
		wantArgs := []string{
			"/usr/bin/systemd-run",
			"--user", "--scope", "--collect", "--quiet",
			"--description=herdr server",
			"-p", "OOMPolicy=continue",
			"-p", "MemoryHigh=178257M",
			"-p", "MemoryMax=209715M",
			"--",
			bin, "server",
		}
		if !reflect.DeepEqual(cmd.Args, wantArgs) {
			t.Fatalf("Args = %v, want %v", cmd.Args, wantArgs)
		}
	})

	t.Run("systemd_user_scope_old_systemd_omits_oom_policy_but_keeps_memory_limits", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		herdrGOOS = "linux"
		herdrSystemdUserMemoryAvailable = func() bool { return true }
		herdrSystemdScopeOOMPolicySupported = func() bool { return false }
		herdrMemTotalBytes = func() (uint64, bool) { return 256 * herdrGiB, true }
		cmd := buildHerdrServerCmd(bin, home, "/usr/bin/systemd-run")
		wantArgs := []string{
			"/usr/bin/systemd-run",
			"--user", "--scope", "--collect", "--quiet",
			"--description=herdr server",
			"-p", "MemoryHigh=178257M",
			"-p", "MemoryMax=209715M",
			"--",
			bin, "server",
		}
		if !reflect.DeepEqual(cmd.Args, wantArgs) {
			t.Fatalf("Args = %v, want %v", cmd.Args, wantArgs)
		}
		if sum := herdrCmdMemorySummary(cmd); sum != "MemoryHigh=178257M, MemoryMax=209715M" {
			t.Fatalf("herdrCmdMemorySummary = %q", sum)
		}
	})

	t.Run("systemd_user_scope_with_env_override", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		herdrGOOS = "linux"
		herdrSystemdUserMemoryAvailable = func() bool { return true }
		herdrMemTotalBytes = func() (uint64, bool) { return 16 * herdrGiB, true }
		herdrGetenv = func(k string) string {
			if k == herdrMemoryMaxEnv {
				return "100G"
			}
			return ""
		}
		cmd := buildHerdrServerCmd(bin, home, "/usr/bin/systemd-run")
		wantArgs := []string{
			"/usr/bin/systemd-run",
			"--user", "--scope", "--collect", "--quiet",
			"--description=herdr server",
			"-p", "OOMPolicy=continue",
			"-p", "MemoryHigh=85G",
			"-p", "MemoryMax=100G",
			"--",
			bin, "server",
		}
		if !reflect.DeepEqual(cmd.Args, wantArgs) {
			t.Fatalf("Args = %v, want %v", cmd.Args, wantArgs)
		}
	})

	t.Run("systemd_user_scope_with_env_off_disables_limits", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		herdrGOOS = "linux"
		probeCalled := false
		herdrSystemdUserMemoryAvailable = func() bool {
			probeCalled = true
			return true
		}
		herdrMemTotalBytes = func() (uint64, bool) { return 256 * herdrGiB, true }
		herdrGetenv = func(k string) string {
			if k == herdrMemoryMaxEnv {
				return "off"
			}
			return ""
		}
		cmd := buildHerdrServerCmd(bin, home, "/usr/bin/systemd-run")
		if probeCalled {
			t.Fatal("expected cgroup memory probe to be skipped when CALICO_HERDR_MEMORY_MAX=off")
		}
		wantArgs := []string{
			"/usr/bin/systemd-run",
			"--user", "--scope", "--collect", "--quiet",
			"--description=herdr server",
			"--",
			bin, "server",
		}
		if !reflect.DeepEqual(cmd.Args, wantArgs) {
			t.Fatalf("Args = %v, want %v", cmd.Args, wantArgs)
		}
	})

	t.Run("non_linux_never_attaches_memory_limits", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		herdrGOOS = "darwin"
		herdrSystemdUserMemoryAvailable = func() bool {
			t.Fatal("unexpected cgroup memory probe on darwin")
			return true
		}
		herdrMemTotalBytes = func() (uint64, bool) {
			t.Fatal("unexpected /proc/meminfo read on darwin")
			return 256 * herdrGiB, true
		}
		cmd := buildHerdrServerCmd(bin, home, "/usr/bin/systemd-run")
		wantArgs := []string{
			"/usr/bin/systemd-run",
			"--user", "--scope", "--collect", "--quiet",
			"--description=herdr server",
			"--",
			bin, "server",
		}
		if !reflect.DeepEqual(cmd.Args, wantArgs) {
			t.Fatalf("Args = %v, want %v", cmd.Args, wantArgs)
		}
		if want := filepath.Join(home, ".calico"); cmd.Dir != want { // out of TCC-protected $HOME
			t.Fatalf("darwin Dir = %q, want %q", cmd.Dir, want)
		}
	})
}

func TestStartHerdrServerSystemdScopeAndFallbacks(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, "herdr")

	t.Run("linux_uses_systemd_run_scope_nonblocking", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		herdrGOOS = "linux"
		herdrUserHomeDir = func() (string, error) { return home, nil }
		herdrFindBin = func(name, h string) string { return bin }
		herdrLookPath = func(file string) (string, error) {
			if file == "systemd-run" {
				return "/usr/bin/systemd-run", nil
			}
			return "", exec.ErrNotFound
		}
		herdrSystemdUserReachable = func() bool { return true }

		var mu sync.Mutex
		var started []*exec.Cmd
		releaseWait := make(chan struct{})
		waitDone := make(chan struct{})
		herdrStartCmd = func(cmd *exec.Cmd) error {
			mu.Lock()
			started = append(started, cmd)
			mu.Unlock()
			return nil
		}
		herdrWaitCmd = func(cmd *exec.Cmd) error {
			<-releaseWait
			close(waitDone)
			return nil
		}

		if ok := startHerdrServer(); !ok {
			t.Fatal("startHerdrServer() = false, want true")
		}
		// Return must be non-blocking even while Wait has not completed.
		mu.Lock()
		gotCount := len(started)
		first := started[0]
		mu.Unlock()
		if gotCount != 1 {
			t.Fatalf("started %d commands, want 1", gotCount)
		}
		wantArgs := []string{
			"/usr/bin/systemd-run",
			"--user", "--scope", "--collect", "--quiet",
			"--description=herdr server",
			"--",
			bin, "server",
		}
		if !reflect.DeepEqual(first.Args, wantArgs) {
			t.Fatalf("Args = %v, want %v", first.Args, wantArgs)
		}
		if first.Dir != home || first.SysProcAttr == nil || !first.SysProcAttr.Setsid {
			t.Fatalf("unexpected Dir/SysProcAttr: dir=%q attr=%+v", first.Dir, first.SysProcAttr)
		}
		close(releaseWait)
		select {
		case <-waitDone:
		case <-time.After(2 * time.Second):
			t.Fatal("background Wait did not finish")
		}
	})

	t.Run("linux_uses_systemd_run_scope_with_memory_limits_when_available", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		herdrGOOS = "linux"
		herdrUserHomeDir = func() (string, error) { return home, nil }
		herdrFindBin = func(name, h string) string { return bin }
		herdrLookPath = func(file string) (string, error) {
			if file == "systemd-run" {
				return "/usr/bin/systemd-run", nil
			}
			return "", exec.ErrNotFound
		}
		herdrSystemdUserReachable = func() bool { return true }
		herdrSystemdUserMemoryAvailable = func() bool { return true }
		herdrMemTotalBytes = func() (uint64, bool) { return 256 * herdrGiB, true }

		var got *exec.Cmd
		waitDone := make(chan struct{})
		herdrStartCmd = func(cmd *exec.Cmd) error {
			got = cmd
			return nil
		}
		herdrWaitCmd = func(cmd *exec.Cmd) error {
			close(waitDone)
			return nil
		}

		if ok := startHerdrServer(); !ok {
			t.Fatal("startHerdrServer() = false, want true")
		}
		<-waitDone
		wantArgs := []string{
			"/usr/bin/systemd-run",
			"--user", "--scope", "--collect", "--quiet",
			"--description=herdr server",
			"-p", "OOMPolicy=continue",
			"-p", "MemoryHigh=178257M",
			"-p", "MemoryMax=209715M",
			"--",
			bin, "server",
		}
		if !reflect.DeepEqual(got.Args, wantArgs) {
			t.Fatalf("Args = %v, want %v", got.Args, wantArgs)
		}
		if sum := herdrCmdMemorySummary(got); sum != "OOMPolicy=continue, MemoryHigh=178257M, MemoryMax=209715M" {
			t.Fatalf("herdrCmdMemorySummary = %q", sum)
		}
	})

	t.Run("linux_missing_systemd_run_falls_back_to_setsid", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		herdrGOOS = "linux"
		herdrUserHomeDir = func() (string, error) { return home, nil }
		herdrFindBin = func(name, h string) string { return bin }
		herdrLookPath = func(file string) (string, error) { return "", exec.ErrNotFound }
		probeCalled := false
		herdrSystemdUserReachable = func() bool {
			probeCalled = true
			return true
		}

		var got *exec.Cmd
		waitDone := make(chan struct{})
		herdrStartCmd = func(cmd *exec.Cmd) error {
			got = cmd
			return nil
		}
		herdrWaitCmd = func(cmd *exec.Cmd) error {
			close(waitDone)
			return nil
		}

		if ok := startHerdrServer(); !ok {
			t.Fatal("startHerdrServer() = false, want true")
		}
		<-waitDone
		if probeCalled {
			t.Fatal("expected systemd session probe to be skipped when systemd-run is absent")
		}
		if !reflect.DeepEqual(got.Args, []string{bin, "server"}) {
			t.Fatalf("Args = %v, want [%s server]", got.Args, bin)
		}
		if got.SysProcAttr == nil || !got.SysProcAttr.Setsid {
			t.Fatalf("expected Setsid=true, got %+v", got.SysProcAttr)
		}
	})

	t.Run("linux_unreachable_user_session_falls_back_to_setsid", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		herdrGOOS = "linux"
		herdrUserHomeDir = func() (string, error) { return home, nil }
		herdrFindBin = func(name, h string) string { return bin }
		herdrLookPath = func(file string) (string, error) { return "/usr/bin/systemd-run", nil }
		herdrSystemdUserReachable = func() bool { return false }

		var got *exec.Cmd
		waitDone := make(chan struct{})
		herdrStartCmd = func(cmd *exec.Cmd) error {
			got = cmd
			return nil
		}
		herdrWaitCmd = func(cmd *exec.Cmd) error {
			close(waitDone)
			return nil
		}

		if ok := startHerdrServer(); !ok {
			t.Fatal("startHerdrServer() = false, want true")
		}
		<-waitDone
		if !reflect.DeepEqual(got.Args, []string{bin, "server"}) {
			t.Fatalf("Args = %v, want [%s server]", got.Args, bin)
		}
	})

	t.Run("linux_systemd_run_start_error_falls_back_synchronously", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		herdrGOOS = "linux"
		herdrUserHomeDir = func() (string, error) { return home, nil }
		herdrFindBin = func(name, h string) string { return bin }
		herdrLookPath = func(file string) (string, error) { return "/usr/bin/systemd-run", nil }
		herdrSystemdUserReachable = func() bool { return true }

		var calls [][]string
		waitDone := make(chan struct{})
		herdrStartCmd = func(cmd *exec.Cmd) error {
			calls = append(calls, append([]string(nil), cmd.Args...))
			if len(calls) == 1 {
				return errors.New("permission denied")
			}
			return nil
		}
		herdrWaitCmd = func(cmd *exec.Cmd) error {
			close(waitDone)
			return nil
		}

		if ok := startHerdrServer(); !ok {
			t.Fatal("startHerdrServer() = false, want true after setsid fallback")
		}
		<-waitDone
		if len(calls) != 2 {
			t.Fatalf("expected 2 start attempts (systemd-run + setsid fallback), got %d: %v", len(calls), calls)
		}
		if calls[0][0] != "/usr/bin/systemd-run" {
			t.Fatalf("first attempt = %v, want systemd-run", calls[0])
		}
		if !reflect.DeepEqual(calls[1], []string{bin, "server"}) {
			t.Fatalf("fallback attempt = %v, want [%s server]", calls[1], bin)
		}
	})

	t.Run("linux_systemd_run_early_exit_falls_back_to_setsid", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		herdrGOOS = "linux"
		herdrUserHomeDir = func() (string, error) { return home, nil }
		herdrFindBin = func(name, h string) string { return bin }
		herdrLookPath = func(file string) (string, error) { return "/usr/bin/systemd-run", nil }
		herdrSystemdUserReachable = func() bool { return true }
		herdrSystemdFallbackWindow = 2 * time.Second

		var mu sync.Mutex
		var calls [][]string
		fbWaited := make(chan struct{})
		herdrStartCmd = func(cmd *exec.Cmd) error {
			mu.Lock()
			calls = append(calls, append([]string(nil), cmd.Args...))
			mu.Unlock()
			return nil
		}
		herdrWaitCmd = func(cmd *exec.Cmd) error {
			if cmd.Args[0] == "/usr/bin/systemd-run" {
				return errors.New("exit status 1")
			}
			close(fbWaited)
			return nil
		}

		if ok := startHerdrServer(); !ok {
			t.Fatal("startHerdrServer() = false, want true")
		}
		select {
		case <-fbWaited:
		case <-time.After(2 * time.Second):
			t.Fatal("expected early-exit fallback to launch direct herdr server")
		}
		mu.Lock()
		defer mu.Unlock()
		if len(calls) != 2 {
			t.Fatalf("expected 2 launch attempts, got %d: %v", len(calls), calls)
		}
		if !reflect.DeepEqual(calls[1], []string{bin, "server"}) {
			t.Fatalf("fallback attempt = %v, want [%s server]", calls[1], bin)
		}
	})

	t.Run("linux_systemd_run_late_exit_does_not_fallback", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		herdrGOOS = "linux"
		herdrUserHomeDir = func() (string, error) { return home, nil }
		herdrFindBin = func(name, h string) string { return bin }
		herdrLookPath = func(file string) (string, error) { return "/usr/bin/systemd-run", nil }
		herdrSystemdUserReachable = func() bool { return true }
		herdrSystemdFallbackWindow = 10 * time.Millisecond

		var mu sync.Mutex
		var calls [][]string
		waitDone := make(chan struct{})
		herdrStartCmd = func(cmd *exec.Cmd) error {
			mu.Lock()
			calls = append(calls, append([]string(nil), cmd.Args...))
			mu.Unlock()
			return nil
		}
		herdrWaitCmd = func(cmd *exec.Cmd) error {
			time.Sleep(30 * time.Millisecond)
			defer close(waitDone)
			return errors.New("signal: terminated")
		}

		if ok := startHerdrServer(); !ok {
			t.Fatal("startHerdrServer() = false, want true")
		}
		<-waitDone
		mu.Lock()
		defer mu.Unlock()
		if len(calls) != 1 {
			t.Fatalf("late exit must not trigger fallback, got %d attempts: %v", len(calls), calls)
		}
	})

	t.Run("darwin_never_invokes_systemd_run", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		herdrGOOS = "darwin"
		herdrUserHomeDir = func() (string, error) { return home, nil }
		herdrFindBin = func(name, h string) string { return bin }
		herdrLookPath = func(file string) (string, error) {
			t.Fatalf("unexpected LookPath(%q) on darwin", file)
			return "", exec.ErrNotFound
		}
		herdrSystemdUserReachable = func() bool {
			t.Fatal("unexpected systemd user probe on darwin")
			return false
		}

		var got *exec.Cmd
		waitDone := make(chan struct{})
		herdrStartCmd = func(cmd *exec.Cmd) error {
			got = cmd
			return nil
		}
		herdrWaitCmd = func(cmd *exec.Cmd) error {
			close(waitDone)
			return nil
		}

		if ok := startHerdrServer(); !ok {
			t.Fatal("startHerdrServer() = false, want true")
		}
		<-waitDone
		if !reflect.DeepEqual(got.Args, []string{bin, "server"}) {
			t.Fatalf("Args = %v, want [%s server]", got.Args, bin)
		}
		if got.SysProcAttr == nil || !got.SysProcAttr.Setsid {
			t.Fatalf("expected Setsid=true on darwin, got %+v", got.SysProcAttr)
		}
	})
}

func TestProbeHerdrSystemdUserSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub test")
	}

	writeStub := func(t *testing.T, body string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "systemctl")
		if err := writeExecFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	t.Run("reachable", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		p := writeStub(t, "#!/bin/sh\n[ \"$1\" = \"--user\" ] && [ \"$2\" = \"show-environment\" ] && exit 0\nexit 1\n")
		herdrLookPath = func(file string) (string, error) { return p, nil }
		if !probeHerdrSystemdUserSession() {
			t.Fatal("probeHerdrSystemdUserSession() = false, want true")
		}
	})

	t.Run("unreachable", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		p := writeStub(t, "#!/bin/sh\nexit 1\n")
		herdrLookPath = func(file string) (string, error) { return p, nil }
		if probeHerdrSystemdUserSession() {
			t.Fatal("probeHerdrSystemdUserSession() = true, want false")
		}
	})

	t.Run("timeout_does_not_hang", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		p := writeStub(t, "#!/bin/sh\nexec sleep 5\n")
		herdrLookPath = func(file string) (string, error) { return p, nil }
		herdrSystemdProbeTimeout = 100 * time.Millisecond
		start := time.Now()
		if probeHerdrSystemdUserSession() {
			t.Fatal("probeHerdrSystemdUserSession() = true on hanging systemctl, want false")
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("probe took %v, expected bounded timeout", elapsed)
		}
	})
}

func TestParseMemInfoTotalBytes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		raw    string
		want   uint64
		wantOK bool
	}{
		{
			name:   "typical_256g_host",
			raw:    "MemTotal:       268435456 kB\nMemFree:        123456 kB\n",
			want:   256 * herdrGiB,
			wantOK: true,
		},
		{
			name:   "realistic_linux_meminfo",
			raw:    "MemTotal:       259532404 kB\nMemAvailable:   240000000 kB\n",
			want:   259532404 * 1024,
			wantOK: true,
		},
		{
			name:   "missing_memtotal",
			raw:    "MemFree:        1024 kB\n",
			want:   0,
			wantOK: false,
		},
		{
			name:   "zero_value",
			raw:    "MemTotal:       0 kB\n",
			want:   0,
			wantOK: false,
		},
		{
			name:   "bad_unit",
			raw:    "MemTotal:       1024 pancakes\n",
			want:   0,
			wantOK: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseMemInfoTotalBytes(tc.raw)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("parseMemInfoTotalBytes = (%d, %v), want (%d, %v)", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestCalcHerdrMemoryLimits(t *testing.T) {
	t.Parallel()

	t.Run("auto_boundaries", func(t *testing.T) {
		cases := []struct {
			name     string
			memTotal uint64
			wantOK   bool
			wantMax  string
			wantHigh string
		}{
			{name: "zero_host", memTotal: 0, wantOK: false},
			{name: "4g_host_disabled", memTotal: 4 * herdrGiB, wantOK: false},
			{name: "7g_host_below_threshold", memTotal: 7 * herdrGiB, wantOK: false},
			// 8 GiB threshold: reserve = max(20%=1.6G, 2G) = 2 GiB -> 6 GiB max, 85% = 5222M high
			{name: "8g_exact_threshold", memTotal: 8 * herdrGiB, wantOK: true, wantMax: "6G", wantHigh: "5222M"},
			// 10 GiB: reserve = max(20%=2G, 2G) = 2 GiB -> 8 GiB max, 85% = 6963M high
			{name: "10g_host", memTotal: 10 * herdrGiB, wantOK: true, wantMax: "8G", wantHigh: "6963M"},
			// 16 GiB: reserve = max(20%=3.2G, 2G) = 3.2 GiB -> 12.8 GiB (13107M) max, 85% = 11140M high
			{name: "16g_host", memTotal: 16 * herdrGiB, wantOK: true, wantMax: "13107M", wantHigh: "11140M"},
			// 31 GiB: reserve = 20% (6.2 GiB) -> 24.8 GiB (25395M) max, 85% = 21585M high
			{name: "31g_host", memTotal: 31 * herdrGiB, wantOK: true, wantMax: "25395M", wantHigh: "21585M"},
			// 32 GiB large-host boundary: reserve capped at 50% -> 16 GiB max, 85% = 13.6 GiB (13926M) high
			{name: "32g_exact_threshold", memTotal: 32 * herdrGiB, wantOK: true, wantMax: "16G", wantHigh: "13926M"},
			// 48 GiB: reserve capped at 50% -> 24 GiB max, 85% = 20.4 GiB (20889M) high
			{name: "48g_host", memTotal: 48 * herdrGiB, wantOK: true, wantMax: "24G", wantHigh: "20889M"},
			// 64 GiB: reserve = 32 GiB -> 32 GiB max, 85% = 27.2 GiB (27852M) high
			{name: "64g_host", memTotal: 64 * herdrGiB, wantOK: true, wantMax: "32G", wantHigh: "27852M"},
			// 128 GiB: reserve = 32 GiB -> 96 GiB max, 85% = 81.6 GiB (83558M) high
			{name: "128g_host", memTotal: 128 * herdrGiB, wantOK: true, wantMax: "96G", wantHigh: "83558M"},
			// 160 GiB: exact 20% == 32 GiB junction -> 128 GiB max
			{name: "160g_host", memTotal: 160 * herdrGiB, wantOK: true, wantMax: "128G", wantHigh: "111411M"},
			// 256 GiB: reserve = 20% (51.2 GiB / ~55 GB) -> 204.8 GiB (209715M) max, 178257M high
			{name: "256g_host", memTotal: 256 * herdrGiB, wantOK: true, wantMax: "209715M", wantHigh: "178257M"},
			// 512 GiB: reserve = 20% (102.4 GiB) -> 409.6 GiB (419430M) max
			{name: "512g_host", memTotal: 512 * herdrGiB, wantOK: true, wantMax: "419430M", wantHigh: "356515M"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, ok := calcHerdrMemoryLimits(tc.memTotal, "")
				if ok != tc.wantOK {
					t.Fatalf("ok = %v, want %v (got=%+v)", ok, tc.wantOK, got)
				}
				if !ok {
					return
				}
				gotMax := formatSystemdMemorySize(got.MaxBytes)
				gotHigh := formatSystemdMemorySize(got.HighBytes)
				if gotMax != tc.wantMax || gotHigh != tc.wantHigh {
					t.Fatalf("got (High=%s, Max=%s), want (High=%s, Max=%s)", gotHigh, gotMax, tc.wantHigh, tc.wantMax)
				}
				if got.HighBytes >= got.MaxBytes {
					t.Fatalf("expected HighBytes (%d) < MaxBytes (%d)", got.HighBytes, got.MaxBytes)
				}
				if got.MaxBytes >= tc.memTotal {
					t.Fatalf("expected MaxBytes (%d) < memTotal (%d)", got.MaxBytes, tc.memTotal)
				}
			})
		}
	})

	t.Run("env_overrides", func(t *testing.T) {
		cases := []struct {
			name     string
			memTotal uint64
			env      string
			wantOK   bool
			wantMax  string
			wantHigh string
		}{
			{name: "explicit_G_on_small_host", memTotal: 16 * herdrGiB, env: "8G", wantOK: true, wantMax: "8G", wantHigh: "6963M"},
			{name: "explicit_GiB_case_insensitive", memTotal: 256 * herdrGiB, env: "  100gib ", wantOK: true, wantMax: "100G", wantHigh: "85G"},
			{name: "explicit_fractional_G", memTotal: 64 * herdrGiB, env: "1.5G", wantOK: true, wantMax: "1536M", wantHigh: "1305M"},
			{name: "explicit_M", memTotal: 64 * herdrGiB, env: "512M", wantOK: true, wantMax: "512M", wantHigh: "435M"},
			{name: "explicit_raw_bytes", memTotal: 64 * herdrGiB, env: "1073741824", wantOK: true, wantMax: "1G", wantHigh: "870M"},
			{name: "explicit_percent", memTotal: 200 * herdrGiB, env: "75%", wantOK: true, wantMax: "150G", wantHigh: "130560M"},
			{name: "explicit_auto_uses_host_formula", memTotal: 128 * herdrGiB, env: "auto", wantOK: true, wantMax: "96G", wantHigh: "83558M"},
			{name: "invalid_falls_back_to_auto_on_large_host", memTotal: 128 * herdrGiB, env: "not-a-size", wantOK: true, wantMax: "96G", wantHigh: "83558M"},
			{name: "too_small_override_falls_back_to_auto", memTotal: 128 * herdrGiB, env: "16M", wantOK: true, wantMax: "96G", wantHigh: "83558M"},
			{name: "invalid_on_small_host_stays_disabled", memTotal: 4 * herdrGiB, env: "bogus", wantOK: false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, ok := calcHerdrMemoryLimits(tc.memTotal, tc.env)
				if ok != tc.wantOK {
					t.Fatalf("ok = %v, want %v (got=%+v)", ok, tc.wantOK, got)
				}
				if !ok {
					return
				}
				gotMax := formatSystemdMemorySize(got.MaxBytes)
				gotHigh := formatSystemdMemorySize(got.HighBytes)
				if gotMax != tc.wantMax || gotHigh != tc.wantHigh {
					t.Fatalf("env=%q got (High=%s, Max=%s), want (High=%s, Max=%s)", tc.env, gotHigh, gotMax, tc.wantHigh, tc.wantMax)
				}
			})
		}
	})

	t.Run("disable_switches", func(t *testing.T) {
		for _, offVal := range []string{"off", "OFF", " 0 ", "false", "no", "none", "disable", "disabled", "infinity"} {
			if got, ok := calcHerdrMemoryLimits(256*herdrGiB, offVal); ok {
				t.Fatalf("env=%q expected disabled, got %+v", offVal, got)
			}
		}
	})
}

func TestProbeHerdrSystemdUserMemoryController(t *testing.T) {
	t.Run("cgroup_v2_delegated_memory_returns_true", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		herdrGOOS = "linux"
		herdrGetUID = func() int { return 1001 }
		root := t.TempDir()
		herdrCgroupRoot = root
		herdrProcSelfCgroupPath = filepath.Join(root, "missing-self-cgroup")
		if err := os.WriteFile(filepath.Join(root, "cgroup.controllers"), []byte("cpuset cpu io memory hugetlb pids\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		userDir := filepath.Join(root, "user.slice", "user-1001.slice", "user@1001.service")
		if err := os.MkdirAll(userDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(userDir, "cgroup.controllers"), []byte("cpu memory pids\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if !probeHerdrSystemdUserMemoryController() {
			t.Fatal("probeHerdrSystemdUserMemoryController() = false, want true")
		}
	})

	t.Run("cgroup_v2_without_memory_delegation_returns_false", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		herdrGOOS = "linux"
		herdrGetUID = func() int { return 1001 }
		root := t.TempDir()
		herdrCgroupRoot = root
		herdrProcSelfCgroupPath = filepath.Join(root, "missing-self-cgroup")
		if err := os.WriteFile(filepath.Join(root, "cgroup.controllers"), []byte("cpu memory pids\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		userDir := filepath.Join(root, "user.slice", "user-1001.slice", "user@1001.service")
		if err := os.MkdirAll(userDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(userDir, "cgroup.controllers"), []byte("pids\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if probeHerdrSystemdUserMemoryController() {
			t.Fatal("probeHerdrSystemdUserMemoryController() = true, want false when memory not delegated")
		}
	})

	t.Run("cgroup_v2_proc_self_cgroup_fallback_returns_true", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		herdrGOOS = "linux"
		herdrGetUID = func() int { return 1001 }
		root := t.TempDir()
		herdrCgroupRoot = root
		if err := os.WriteFile(filepath.Join(root, "cgroup.controllers"), []byte("cpu memory pids\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		customDir := filepath.Join(root, "custom.slice", "user@1001.service")
		if err := os.MkdirAll(customDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(customDir, "cgroup.controllers"), []byte("memory pids\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		selfCG := filepath.Join(t.TempDir(), "cgroup")
		if err := os.WriteFile(selfCG, []byte("0::/custom.slice/user@1001.service/app.slice/calico.service\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		herdrProcSelfCgroupPath = selfCG
		if !probeHerdrSystemdUserMemoryController() {
			t.Fatal("probeHerdrSystemdUserMemoryController() = false, want true via /proc/self/cgroup")
		}
	})

	t.Run("cgroup_v1_no_root_controllers_returns_false", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		herdrGOOS = "linux"
		herdrGetUID = func() int { return 1001 }
		herdrCgroupRoot = t.TempDir() // no cgroup.controllers file -> legacy cgroup v1
		if probeHerdrSystemdUserMemoryController() {
			t.Fatal("probeHerdrSystemdUserMemoryController() = true on cgroup v1, want false")
		}
	})

	t.Run("darwin_returns_false", func(t *testing.T) {
		stubHerdrLaunchHooks(t)
		herdrGOOS = "darwin"
		if probeHerdrSystemdUserMemoryController() {
			t.Fatal("probeHerdrSystemdUserMemoryController() = true on darwin, want false")
		}
	})
}

func TestBumpWorkerOOMScoreAdj(t *testing.T) {
	origGOOS, origProc, origSelf := memGuardGOOS, memGuardProcRoot, memGuardSelfPID
	t.Cleanup(func() {
		memGuardGOOS, memGuardProcRoot, memGuardSelfPID = origGOOS, origProc, origSelf
	})
	proc := t.TempDir()
	memGuardGOOS = "linux"
	memGuardProcRoot = proc
	memGuardSelfPID = func() int { return 999 }

	mkProc := func(pid, ppid, adj int) {
		t.Helper()
		dir := filepath.Join(proc, strconv.Itoa(pid))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "status"), []byte("Name:\tproc\nPPid:\t"+strconv.Itoa(ppid)+"\nVmRSS:\t1024 kB\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "oom_score_adj"), []byte(strconv.Itoa(adj)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	readAdj := func(pid int) int {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(proc, strconv.Itoa(pid), "oom_score_adj"))
		if err != nil {
			t.Fatal(err)
		}
		v, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	// Self (999), router shell (200), worker shell (300 -> child 301 -> grandchild 302), already-high (303).
	mkProc(999, 1, 0)
	mkProc(200, 1, 0)
	mkProc(300, 1, 0)
	mkProc(301, 300, 100)
	mkProc(302, 301, 0)
	mkProc(303, 300, 750)

	// One-way check: never touches self or PID <= 1, never lowers 750 -> 500.
	if bumpProcessOOMScoreAdj(999, workerOOMScoreAdj) {
		t.Fatal("must never touch current process oom_score_adj")
	}
	if bumpProcessOOMScoreAdj(1, workerOOMScoreAdj) {
		t.Fatal("must never touch PID 1")
	}
	if bumpProcessOOMScoreAdj(303, workerOOMScoreAdj) {
		t.Fatal("must not overwrite higher oom_score_adj downward")
	}
	if got := readAdj(303); got != 750 {
		t.Fatalf("pid 303 adj = %d, want 750", got)
	}

	// Wire a tiny mock herdr returning ProcessInfo for router and worker panes.
	conn := &herdrConn{
		dial: func(ctx context.Context) (net.Conn, error) {
			c1, c2 := net.Pipe()
			go func() {
				defer c2.Close()
				line, err := bufio.NewReader(c2).ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct {
					ID     string         `json:"id"`
					Params map[string]any `json:"params"`
				}
				_ = json.Unmarshal(line, &req)
				pid := 0
				switch req.Params["pane_id"] {
				case "w-router:p1":
					pid = 200
				case "w-wk:p1":
					pid = 300
				}
				b, _ := json.Marshal(map[string]any{
					"id":     req.ID,
					"result": map[string]any{"process_info": map[string]any{"pane_id": req.Params["pane_id"], "shell_pid": pid}},
				})
				_, _ = c2.Write(append(b, '\n'))
			}()
			return c1, nil
		},
	}
	srv := &Server{herdr: &Herdr{local: &Machine{ID: "", Local: true, Online: true, conn: conn}}}

	// Router & Dream must NEVER be bumped.
	srv.raiseWorkerPaneOOMScoreAdj(context.Background(), "w-router:p1", routerName)
	srv.raiseWorkerPaneOOMScoreAdj(context.Background(), "w-router:p1", dreamName)
	if got := readAdj(200); got != 0 {
		t.Fatalf("router shell oom_score_adj = %d, want 0", got)
	}

	// Non-Router worker pane raises shell + children + grandchildren to +500, preserving 750.
	srv.raiseWorkerPaneOOMScoreAdj(context.Background(), "w-wk:p1", "wk-1")
	for _, pid := range []int{300, 301, 302} {
		if got := readAdj(pid); got != workerOOMScoreAdj {
			t.Fatalf("worker tree pid %d oom_score_adj = %d, want %d", pid, got, workerOOMScoreAdj)
		}
	}
	if got := readAdj(303); got != 750 || readAdj(999) != 0 {
		t.Fatalf("unexpected adj changes: pid303=%d self=%d", readAdj(303), readAdj(999))
	}
}

func TestProbeHerdrSystemdScopeOOMPolicy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub test")
	}
	for _, tc := range []struct {
		raw     string
		wantVer int
		wantOK  bool
	}{
		{"systemd 249 (249.11-0ubuntu3.12)\n+PAM", 249, true},
		{"systemd 252 (252.30-1~deb12u2)\n+PAM", 252, true},
		{"systemd 253 (253.5-1)\n+PAM", 253, true},
		{"systemd 255.4 (255.4-1ubuntu8.4)", 255, true},
		{"systemd v256\n", 256, true},
		{"not systemd output", 0, false},
	} {
		got, ok := parseSystemdMajorVersion(tc.raw)
		if ok != tc.wantOK || got != tc.wantVer {
			t.Fatalf("parseSystemdMajorVersion(%q) = (%d, %v), want (%d, %v)", tc.raw, got, ok, tc.wantVer, tc.wantOK)
		}
	}

	writeStub := func(t *testing.T, body string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "systemctl")
		if err := writeExecFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, tc := range []struct {
		name string
		out  string
		want bool
	}{
		{"v249_unsupported", "systemd 249 (249.11-0ubuntu3.12)", false},
		{"v252_unsupported", "systemd 252 (252.30-1~deb12u2)", false},
		{"v253_supported", "systemd 253 (253.0)", true},
		{"v255_supported", "systemd 255 (255.4)", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubHerdrLaunchHooks(t)
			herdrGOOS = "linux"
			p := writeStub(t, "#!/bin/sh\n[ \"$1\" = \"--version\" ] && echo '"+tc.out+"' && exit 0\nexit 1\n")
			herdrLookPath = func(file string) (string, error) { return p, nil }
			if got := probeHerdrSystemdScopeOOMPolicy(); got != tc.want {
				t.Fatalf("probeHerdrSystemdScopeOOMPolicy(%s) = %v, want %v", tc.name, got, tc.want)
			}
		})
	}
}
