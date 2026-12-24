package calico

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestInstallScriptPortHelper is invoked as a subprocess by
// TestInstallScriptContainerFallback to act as a realistic long-lived server
// that binds a TCP port and fails fast with "address already in use" if an old
// process was not properly terminated.
func TestInstallScriptPortHelper(t *testing.T) {
	addr := os.Getenv("CALICO_TEST_LISTEN_ADDR")
	if addr == "" {
		return
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "listen %s: %v\n", addr, err)
		os.Exit(1)
	}
	defer ln.Close()
	for {
		c, err := ln.Accept()
		if err != nil {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		_ = c.Close()
	}
}

type leakedHerdrProc struct {
	pid int
	cmd string
}

// guardInstallTestHerdrLeak returns an isolated HERDR_SOCKET_PATH inside tmpDir
// and registers a t.Cleanup guard (running before t.TempDir removes tmpDir)
// verifying that install.sh did not create herdr sockets/state or leave any
// live herdr process scoped to tmpDir. Any leaked process matched to tmpDir is
// terminated before failing the test so regressions cannot leave host orphans.
func guardInstallTestHerdrLeak(t *testing.T, tmpDir, homeDir string) string {
	t.Helper()
	herdrSock := filepath.Join(tmpDir, "herdr.sock")
	t.Cleanup(func() {
		if _, err := os.Stat(herdrSock); err == nil {
			t.Errorf("install.sh leaked isolated herdr socket at %s", herdrSock)
		}
		if homeDir != "" {
			for _, rel := range []string{
				filepath.Join(".config", "herdr"),
				filepath.Join(".local", "state", "herdr"),
			} {
				p := filepath.Join(homeDir, rel)
				if _, err := os.Stat(p); err == nil {
					t.Errorf("install.sh unexpectedly created herdr state path %s", p)
				}
			}
		}
		leaked := findLeakedInstallTestHerdrProcs(tmpDir)
		if len(leaked) == 0 {
			return
		}
		for _, p := range leaked {
			_ = syscall.Kill(p.pid, syscall.SIGTERM)
		}
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			alive := false
			for _, p := range leaked {
				if err := syscall.Kill(p.pid, 0); err == nil {
					alive = true
					break
				}
			}
			if !alive {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		for _, p := range leaked {
			if err := syscall.Kill(p.pid, 0); err == nil {
				_ = syscall.Kill(p.pid, syscall.SIGKILL)
			}
		}
		var desc []string
		for _, p := range leaked {
			desc = append(desc, fmt.Sprintf("pid=%d cmd=%q", p.pid, p.cmd))
		}
		t.Errorf("install.sh leaked %d herdr process(es) scoped to %s: %s", len(leaked), tmpDir, strings.Join(desc, ", "))
	})
	return herdrSock
}

func findLeakedInstallTestHerdrProcs(tmpDir string) []leakedHerdrProc {
	if tmpDir == "" {
		return nil
	}
	needles := []string{tmpDir}
	if realDir, err := filepath.EvalSymlinks(tmpDir); err == nil && realDir != "" && realDir != tmpDir {
		needles = append(needles, realDir)
	}
	containsNeedle := func(s string) bool {
		for _, n := range needles {
			if strings.Contains(s, n) {
				return true
			}
		}
		return false
	}
	selfPID := os.Getpid()
	switch runtime.GOOS {
	case "linux":
		entries, err := os.ReadDir("/proc")
		if err != nil {
			return nil
		}
		var leaked []leakedHerdrProc
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			pid, err := strconv.Atoi(e.Name())
			if err != nil || pid <= 0 || pid == selfPID {
				continue
			}
			rawCmd, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
			if err != nil || len(rawCmd) == 0 {
				continue
			}
			args := strings.Split(strings.TrimRight(string(rawCmd), "\x00"), "\x00")
			if len(args) == 0 || filepath.Base(args[0]) != "herdr" {
				continue
			}
			cmdStr := strings.Join(args, " ")
			matched := containsNeedle(cmdStr)
			if !matched {
				if rawEnv, err := os.ReadFile(filepath.Join("/proc", e.Name(), "environ")); err == nil {
					matched = containsNeedle(string(rawEnv))
				}
			}
			if !matched {
				if cwd, err := os.Readlink(filepath.Join("/proc", e.Name(), "cwd")); err == nil {
					matched = containsNeedle(cwd)
				}
			}
			if matched {
				leaked = append(leaked, leakedHerdrProc{pid: pid, cmd: cmdStr})
			}
		}
		return leaked
	case "darwin":
		out, err := exec.Command("ps", "eww", "-axo", "pid=,command=").Output()
		if err != nil {
			return nil
		}
		var leaked []leakedHerdrProc
		for _, line := range strings.Split(string(out), "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			pid, err := strconv.Atoi(fields[0])
			if err != nil || pid <= 0 || pid == selfPID {
				continue
			}
			if filepath.Base(fields[1]) != "herdr" {
				continue
			}
			if containsNeedle(line) {
				leaked = append(leaked, leakedHerdrProc{pid: pid, cmd: strings.Join(fields[1:min(len(fields), 4)], " ")})
			}
		}
		return leaked
	default:
		return nil
	}
}

func TestInstallScriptContainerFallback(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("Linux no-systemd container fallback test")
	}
	scriptPath, err := filepath.Abs(filepath.Join("..", "..", "docs", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sh", "-n", scriptPath).CombinedOutput(); err != nil {
		t.Fatalf("sh -n docs/install.sh failed: %v\n%s", err, string(out))
	}

	testBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	realSleep, err := exec.LookPath("sleep")
	if err != nil {
		realSleep = "/bin/sleep"
	}

	writeStub := func(t *testing.T, path string) {
		t.Helper()
		body := fmt.Sprintf("#!/bin/sh\nif [ \"${1:-}\" = \"version\" ]; then echo 'calico v0.2.82-test'; exit 0; fi\nexec %q -test.run=^TestInstallScriptPortHelper$\n", testBin)
		if err := writeExecFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeMockHerdr := func(t *testing.T, dir string) {
		t.Helper()
		body := "#!/bin/sh\nif [ \"${1:-}\" = \"status\" ]; then echo 'status: running'; fi\nexit 0\n"
		if err := writeExecFile(filepath.Join(dir, "herdr"), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeShortSleep := func(t *testing.T, dir string) {
		t.Helper()
		body := fmt.Sprintf("#!/bin/sh\nexec %q 0.05\n", realSleep)
		if err := writeExecFile(filepath.Join(dir, "sleep"), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	readPID := func(t *testing.T, pidFile string) int {
		t.Helper()
		b, err := os.ReadFile(pidFile)
		if err != nil {
			t.Fatalf("read pid file %s: %v", pidFile, err)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil || pid <= 0 {
			t.Fatalf("invalid pid %q in %s", string(b), pidFile)
		}
		return pid
	}

	killLater := func(t *testing.T, pid int) {
		t.Helper()
		t.Cleanup(func() {
			if pid > 0 {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		})
	}

	reservePort := func(t *testing.T) string {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()
		return addr
	}

	assertDetachedSession := func(t *testing.T, pid int) {
		t.Helper()
		if _, err := exec.LookPath("setsid"); err != nil {
			return
		}
		out, err := exec.Command("ps", "-o", "pgid=,sid=", "-p", strconv.Itoa(pid)).Output()
		if err != nil {
			t.Fatalf("ps for pid %d failed: %v", pid, err)
		}
		fields := strings.Fields(string(out))
		if len(fields) != 2 {
			t.Fatalf("unexpected ps output for pid %d: %q", pid, string(out))
		}
		want := strconv.Itoa(pid)
		if fields[0] != want || fields[1] != want {
			t.Fatalf("pid %d not detached into own session/pgid: pgid=%s sid=%s", pid, fields[0], fields[1])
		}
	}

	t.Run("systemctl_timeout_prevents_hang", func(t *testing.T) {
		t.Parallel()
		if _, err := exec.LookPath("timeout"); err != nil {
			t.Skip("timeout command not available")
		}
		tmp := t.TempDir()
		homeDir := filepath.Join(tmp, "home")
		binDir := filepath.Join(tmp, "bin")
		mockDir := filepath.Join(tmp, "mock")
		stubBin := filepath.Join(tmp, "calico-stub")
		herdrSock := guardInstallTestHerdrLeak(t, tmp, homeDir)
		for _, d := range []string{homeDir, mockDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		writeStub(t, stubBin)
		writeMockHerdr(t, mockDir)
		writeShortSleep(t, mockDir)
		// Simulate a container where `systemctl --user show-environment` hangs on D-Bus
		// using the real sleep binary so `timeout 3` is genuinely exercised.
		if err := writeExecFile(filepath.Join(mockDir, "systemctl"), []byte(fmt.Sprintf("#!/bin/sh\nexec %q 30\n", realSleep)), 0o755); err != nil {
			t.Fatal(err)
		}

		listenAddr := reservePort(t)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "sh", scriptPath, "hub", "--addr", listenAddr)
		cmd.Env = []string{
			"PATH=" + mockDir + ":" + os.Getenv("PATH"),
			"HOME=" + homeDir,
			"HERDR_SOCKET_PATH=" + herdrSock,
			"CALICO_BIN_DIR=" + binDir,
			"CALICO_BINARY=" + stubBin,
			"CALICO_NO_HERDR=1",
			"CALICO_NO_OPEN=1",
			"CALICO_TEST_LISTEN_ADDR=" + listenAddr,
		}
		start := time.Now()
		out, err := cmd.CombinedOutput()
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("install.sh hub failed after %v: %v\n%s", elapsed, err, string(out))
		}
		if elapsed > 12*time.Second {
			t.Fatalf("install.sh took too long (%v), expected timeout 3s fallback", elapsed)
		}
		pid := readPID(t, filepath.Join(homeDir, ".calico", "hub.pid"))
		killLater(t, pid)
		if !strings.Contains(string(out), "没有 systemd 用户服务") {
			t.Fatalf("expected no-systemd fallback message:\n%s", string(out))
		}
		assertDetachedSession(t, pid)
	})

	t.Run("reinstall_kills_sigstopped_old_pid_and_rebinds_port", func(t *testing.T) {
		t.Parallel()
		tmp := t.TempDir()
		homeDir := filepath.Join(tmp, "home")
		binDir := filepath.Join(tmp, "bin")
		mockDir := filepath.Join(tmp, "mock")
		stubBin := filepath.Join(tmp, "calico-stub")
		herdrSock := guardInstallTestHerdrLeak(t, tmp, homeDir)
		for _, d := range []string{homeDir, mockDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		writeStub(t, stubBin)
		writeMockHerdr(t, mockDir)
		writeShortSleep(t, mockDir)
		if err := writeExecFile(filepath.Join(mockDir, "systemctl"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}

		listenAddr := reservePort(t)
		runHub := func() string {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "sh", scriptPath, "hub", "--addr", listenAddr)
			cmd.Env = []string{
				"PATH=" + mockDir + ":" + os.Getenv("PATH"),
				"HOME=" + homeDir,
				"HERDR_SOCKET_PATH=" + herdrSock,
				"CALICO_BIN_DIR=" + binDir,
				"CALICO_BINARY=" + stubBin,
				"CALICO_NO_HERDR=1",
				"CALICO_NO_OPEN=1",
				"CALICO_TEST_LISTEN_ADDR=" + listenAddr,
			}
			out, err := cmd.CombinedOutput()
			if err != nil {
				logBytes, _ := os.ReadFile(filepath.Join(homeDir, ".calico", "hub.log"))
				t.Fatalf("install.sh hub failed: %v\noutput:\n%s\nhub.log:\n%s", err, string(out), string(logBytes))
			}
			return string(out)
		}

		waitListening := func(label string) {
			t.Helper()
			waitDeadline := time.Now().Add(3 * time.Second)
			var lastErr error
			for time.Now().Before(waitDeadline) {
				conn, err := net.DialTimeout("tcp", listenAddr, 200*time.Millisecond)
				if err == nil {
					_ = conn.Close()
					return
				}
				lastErr = err
				time.Sleep(25 * time.Millisecond)
			}
			t.Fatalf("%s not listening on %s: %v", label, listenAddr, lastErr)
		}

		// 1) Initial install starts hub binding listenAddr.
		runHub()
		pidFile := filepath.Join(homeDir, ".calico", "hub.pid")
		oldPID := readPID(t, pidFile)
		killLater(t, oldPID)
		assertDetachedSession(t, oldPID)

		// Verify the initial server really bound listenAddr.
		waitListening("initial hub")

		// 2) Suspend oldPID with SIGSTOP (T state, ignores SIGTERM just like Ctrl+Z).
		if err := syscall.Kill(oldPID, syscall.SIGSTOP); err != nil {
			t.Fatalf("SIGSTOP old pid %d failed: %v", oldPID, err)
		}
		deadline := time.Now().Add(2 * time.Second)
		stopped := false
		for time.Now().Before(deadline) {
			statOut, _ := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(oldPID)).Output()
			if strings.HasPrefix(strings.TrimSpace(string(statOut)), "T") {
				stopped = true
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if !stopped {
			t.Fatalf("old pid %d did not enter T (stopped) state", oldPID)
		}

		// 3) Reinstall must escalate to kill -9, free listenAddr, and start a new PID.
		runHub()
		newPID := readPID(t, pidFile)
		killLater(t, newPID)
		if newPID == oldPID {
			t.Fatalf("expected a new pid after reinstall, still got %d", newPID)
		}
		if err := syscall.Kill(oldPID, 0); err == nil {
			t.Fatalf("old SIGSTOP'd pid %d is still alive after reinstall", oldPID)
		}
		if err := syscall.Kill(newPID, 0); err != nil {
			t.Fatalf("new pid %d is not alive: %v", newPID, err)
		}
		assertDetachedSession(t, newPID)

		waitListening("reinstalled hub")
	})

	t.Run("fallback_without_setsid", func(t *testing.T) {
		t.Parallel()
		tmp := t.TempDir()
		homeDir := filepath.Join(tmp, "home")
		binDir := filepath.Join(tmp, "bin")
		cleanPathDir := filepath.Join(tmp, "cleanbin")
		stubBin := filepath.Join(tmp, "calico-stub")
		herdrSock := guardInstallTestHerdrLeak(t, tmp, homeDir)
		for _, d := range []string{homeDir, cleanPathDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		writeStub(t, stubBin)

		// Build a PATH directory with all standard commands except setsid, systemctl, and host herdr.
		seen := map[string]bool{"setsid": true, "systemctl": true, "herdr": true, "sleep": true}
		for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, e := range entries {
				name := e.Name()
				if seen[name] {
					continue
				}
				seen[name] = true
				_ = os.Symlink(filepath.Join(dir, name), filepath.Join(cleanPathDir, name))
			}
		}
		writeShortSleep(t, cleanPathDir)

		listenAddr := reservePort(t)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "sh", scriptPath, "hub", "--addr", listenAddr)
		cmd.Env = []string{
			"PATH=" + cleanPathDir,
			"HOME=" + homeDir,
			"HERDR_SOCKET_PATH=" + herdrSock,
			"CALICO_BIN_DIR=" + binDir,
			"CALICO_BINARY=" + stubBin,
			"CALICO_NO_HERDR=1",
			"CALICO_NO_OPEN=1",
			"CALICO_TEST_LISTEN_ADDR=" + listenAddr,
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("install.sh hub without setsid failed: %v\n%s", err, string(out))
		}
		pid := readPID(t, filepath.Join(homeDir, ".calico", "hub.pid"))
		killLater(t, pid)
		if err := syscall.Kill(pid, 0); err != nil {
			t.Fatalf("started pid %d not alive: %v", pid, err)
		}
	})
}

func TestInstallScriptDarwinLaunchdProcessTypeAndBootoutRetry(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("POSIX shell test")
	}
	scriptPath, err := filepath.Abs(filepath.Join("..", "..", "docs", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sh", "-n", scriptPath).CombinedOutput(); err != nil {
		t.Fatalf("sh -n docs/install.sh failed: %v\n%s", err, string(out))
	}

	tmp := t.TempDir()
	homeDir := filepath.Join(tmp, "home")
	binDir := filepath.Join(tmp, "bin")
	mockDir := filepath.Join(tmp, "mock")
	stubBin := filepath.Join(tmp, "calico-stub")
	stateDir := filepath.Join(tmp, "state")
	herdrSock := guardInstallTestHerdrLeak(t, tmp, homeDir)
	for _, d := range []string{homeDir, mockDir, stateDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeExecFile(stubBin, []byte("#!/bin/sh\necho calico v0.2.87-test\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Mock uname to report Darwin/arm64 so docs/install.sh exercises the macOS launchd branch.
	unameStub := "#!/bin/sh\ncase \"${1:-}\" in\n  -s) echo Darwin ;;\n  -m) echo arm64 ;;\n  *) echo Darwin ;;\nesac\n"
	if err := writeExecFile(filepath.Join(mockDir, "uname"), []byte(unameStub), 0o755); err != nil {
		t.Fatal(err)
	}
	// Mock launchctl: print reports job still present twice after bootout (async teardown),
	// and bootstrap fails twice before succeeding on attempt 3.
	launchctlStub := fmt.Sprintf(`#!/bin/sh
set -eu
state=%q
log="${state}/calls.log"
printf '%%s\n' "$*" >> "${log}"
sub="${1:-}"
case "${sub}" in
  bootout)
    echo 0 > "${state}/print_count"
    exit 0
    ;;
  print)
    c=$(cat "${state}/print_count" 2>/dev/null || echo 0)
    c=$((c + 1))
    echo "${c}" > "${state}/print_count"
    if [ "${c}" -le 2 ]; then
      exit 0
    fi
    exit 113
    ;;
  bootstrap)
    c=$(cat "${state}/boot_count" 2>/dev/null || echo 0)
    c=$((c + 1))
    echo "${c}" > "${state}/boot_count"
    if [ "${c}" -le 2 ]; then
      echo "Bootstrap failed: 5: Input/output error" >&2
      exit 5
    fi
    exit 0
    ;;
  *)
    exit 0
    ;;
esac
`, stateDir)
	if err := writeExecFile(filepath.Join(mockDir, "launchctl"), []byte(launchctlStub), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeExecFile(filepath.Join(mockDir, "herdr"), []byte("#!/bin/sh\nif [ \"${1:-}\" = \"status\" ]; then echo 'status: running'; fi\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeExecFile(filepath.Join(mockDir, "sleep"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1) Dry-run plist must use ProcessType=Interactive (not Background).
	dryCmd := exec.Command("sh", scriptPath, "hub")
	dryCmd.Env = []string{
		"PATH=" + mockDir + ":" + os.Getenv("PATH"),
		"HOME=" + homeDir,
		"HERDR_SOCKET_PATH=" + herdrSock,
		"CALICO_BIN_DIR=" + binDir,
		"CALICO_BINARY=" + stubBin,
		"CALICO_DRY_SERVICE=1",
		"CALICO_NO_HERDR=1",
		"CALICO_NO_OPEN=1",
	}
	dryOut, err := dryCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("dry darwin install.sh failed: %v\n%s", err, string(dryOut))
	}
	if !strings.Contains(string(dryOut), "<key>ProcessType</key><string>Interactive</string>") {
		t.Fatalf("expected ProcessType=Interactive in plist, got:\n%s", string(dryOut))
	}
	if strings.Contains(string(dryOut), "<string>Background</string>") {
		t.Fatalf("plist must not use Background ProcessType:\n%s", string(dryOut))
	}

	// 2) Full darwin service install waits for async bootout teardown via print and retries bootstrap.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	runCmd := exec.CommandContext(ctx, "sh", scriptPath, "hub")
	runCmd.Env = []string{
		"PATH=" + mockDir + ":" + os.Getenv("PATH"),
		"HOME=" + homeDir,
		"HERDR_SOCKET_PATH=" + herdrSock,
		"CALICO_BIN_DIR=" + binDir,
		"CALICO_BINARY=" + stubBin,
		"CALICO_NO_HERDR=1",
		"CALICO_NO_OPEN=1",
	}
	out, err := runCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("darwin install.sh failed: %v\n%s", err, string(out))
	}
	callsBytes, err := os.ReadFile(filepath.Join(stateDir, "calls.log"))
	if err != nil {
		t.Fatalf("read launchctl calls: %v", err)
	}
	calls := string(callsBytes)
	if !strings.Contains(calls, "bootout gui/") {
		t.Fatalf("expected launchctl bootout call, got:\n%s", calls)
	}
	if strings.Count(calls, "print gui/") != 3 {
		t.Fatalf("expected 3 launchctl print polls (2 alive + 1 gone), got:\n%s", calls)
	}
	if strings.Count(calls, "bootstrap gui/") != 3 {
		t.Fatalf("expected 3 launchctl bootstrap calls (2 failed + 1 succeeded), got:\n%s", calls)
	}
	plistPath := filepath.Join(homeDir, "Library", "LaunchAgents", "com.calico.hub.plist")
	plistBytes, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatalf("read generated plist: %v", err)
	}
	if !strings.Contains(string(plistBytes), "<key>ProcessType</key><string>Interactive</string>") {
		t.Fatalf("generated plist missing Interactive ProcessType:\n%s", string(plistBytes))
	}
	if !strings.Contains(string(plistBytes), "<key>AbandonProcessGroup</key><true/>") {
		t.Fatalf("generated plist missing AbandonProcessGroup=true:\n%s", string(plistBytes))
	}
}

// TestInstallScriptProxyEnvironmentCapture locks the #t17134 installer
// behavior: the service generator captures all eight canonical proxy variables
// from the terminal running install.sh, escapes values safely, and always merges
// the loopback trio into both no_proxy spellings. Reruns with the same
// environment must produce an identical unit/plist (idempotent refresh).
// Values here are generic fake proxies — never real infrastructure addresses.
func TestInstallScriptProxyEnvironmentCapture(t *testing.T) {
	t.Parallel()
	scriptPath, err := filepath.Abs(filepath.Join("..", "..", "docs", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sh", "-n", scriptPath).CombinedOutput(); err != nil {
		t.Fatalf("sh -n docs/install.sh failed: %v\n%s", err, string(out))
	}

	writeProxyStub := func(t *testing.T, path string) {
		t.Helper()
		if err := writeExecFile(path, []byte("#!/bin/sh\necho calico v0.0-proxy-test\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	unitBlock := func(out string) string {
		start := strings.Index(out, "[Unit]")
		end := strings.Index(out, "WantedBy=default.target")
		if start < 0 || end < 0 || end < start {
			return ""
		}
		return out[start : end+len("WantedBy=default.target")]
	}

	t.Run("linux_systemd", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS != "linux" {
			t.Skip("Linux systemd unit generation test")
		}
		tmp := t.TempDir()
		homeDir := filepath.Join(tmp, "home")
		binDir := filepath.Join(tmp, "bin")
		stubBin := filepath.Join(tmp, "calico-stub")
		herdrSock := guardInstallTestHerdrLeak(t, tmp, homeDir)
		if err := os.MkdirAll(homeDir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeProxyStub(t, stubBin)

		runDry := func() string {
			t.Helper()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "sh", scriptPath, "hub")
			cmd.Env = []string{
				"PATH=" + os.Getenv("PATH"),
				"HOME=" + homeDir,
				"HERDR_SOCKET_PATH=" + herdrSock,
				"CALICO_BIN_DIR=" + binDir,
				"CALICO_BINARY=" + stubBin,
				"CALICO_DRY_SERVICE=1",
				"CALICO_NO_HERDR=1",
				"CALICO_NO_OPEN=1",
				"http_proxy=http://proxy.example.com:3128",
				"ALL_PROXY=socks5://proxy.example.com:1080",
				"NO_PROXY=example.com, 127.0.0.0/8",
				"no_proxy=",
				"HTTP_PROXY=",
				`HTTPS_PROXY=http://proxy.example.com:8080?x="q"\y%z`,
			}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("dry install.sh failed: %v\n%s", err, string(out))
			}
			return string(out)
		}

		first := runDry()
		unit := unitBlock(first)
		if unit == "" {
			t.Fatalf("systemd unit block not found in output:\n%s", first)
		}
		for _, want := range []string{
			`KillMode=process`,
			`Environment="http_proxy=http://proxy.example.com:3128"`,
			`Environment="ALL_PROXY=socks5://proxy.example.com:1080"`,
			// systemd value escaping: quote -> \", backslash -> \\, percent -> %%.
			`Environment="HTTPS_PROXY=http://proxy.example.com:8080?x=\"q\"\\y%%z"`,
			`Environment="no_proxy=example.com,127.0.0.0/8,127.0.0.1,localhost,::1"`,
			`Environment="NO_PROXY=example.com,127.0.0.0/8,127.0.0.1,localhost,::1"`,
		} {
			if !strings.Contains(unit, want) {
				t.Errorf("generated unit missing %q\nunit:\n%s", want, unit)
			}
		}
		// The empty uppercase HTTP_PROXY must not produce an empty Environment line.
		if strings.Contains(unit, `Environment="HTTP_PROXY="`) {
			t.Errorf("empty HTTP_PROXY must be skipped:\n%s", unit)
		}
		// Idempotent refresh: a second dry run with the same env is identical.
		second := unitBlock(runDry())
		if second == "" {
			t.Fatal("second run unit block missing")
		}
		if second != unit {
			t.Fatalf("installer proxy unit not idempotent:\nfirst:\n%s\nsecond:\n%s", unit, second)
		}
	})

	t.Run("darwin_plist", func(t *testing.T) {
		t.Parallel()
		tmp := t.TempDir()
		homeDir := filepath.Join(tmp, "home")
		binDir := filepath.Join(tmp, "bin")
		mockDir := filepath.Join(tmp, "mock")
		stubBin := filepath.Join(tmp, "calico-stub")
		herdrSock := guardInstallTestHerdrLeak(t, tmp, homeDir)
		for _, d := range []string{homeDir, mockDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		writeProxyStub(t, stubBin)
		unameStub := "#!/bin/sh\ncase \"${1:-}\" in\n  -s) echo Darwin ;;\n  -m) echo arm64 ;;\n  *) echo Darwin ;;\nesac\n"
		if err := writeExecFile(filepath.Join(mockDir, "uname"), []byte(unameStub), 0o755); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "sh", scriptPath, "hub")
		cmd.Env = []string{
			"PATH=" + mockDir + ":" + os.Getenv("PATH"),
			"HOME=" + homeDir,
			"HERDR_SOCKET_PATH=" + herdrSock,
			"CALICO_BIN_DIR=" + binDir,
			"CALICO_BINARY=" + stubBin,
			"CALICO_DRY_SERVICE=1",
			"CALICO_NO_HERDR=1",
			"CALICO_NO_OPEN=1",
			"http_proxy=http://proxy.example.com:3128",
			"HTTPS_PROXY=http://proxy.example.com:8080",
			"NO_PROXY=example.com",
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("darwin dry install.sh failed: %v\n%s", err, string(out))
		}
		plist := string(out)
		for _, want := range []string{
			`<key>AbandonProcessGroup</key><true/>`,
			`<key>EnvironmentVariables</key>`,
			`<key>PATH</key><string>`,
			`<key>http_proxy</key><string>http://proxy.example.com:3128</string>`,
			`<key>HTTPS_PROXY</key><string>http://proxy.example.com:8080</string>`,
			`<key>no_proxy</key><string>example.com,127.0.0.1,localhost,::1</string>`,
			`<key>NO_PROXY</key><string>example.com,127.0.0.1,localhost,::1</string>`,
		} {
			if !strings.Contains(plist, want) {
				t.Errorf("generated plist missing %q\nplist output:\n%s", want, plist)
			}
		}
	})
}

// TestInstallScriptNoHerdrOptOut verifies that setting CALICO_NO_HERDR=1 makes
// docs/install.sh's check_herdr() return immediately without probing PATH or
// ~/.local/bin/herdr, without launching `herdr server`, and without running
// integration checks — while leaving normal non-opt-out behavior intact.
func TestInstallScriptNoHerdrOptOut(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("POSIX shell test")
	}
	scriptPath, err := filepath.Abs(filepath.Join("..", "..", "docs", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sh", "-n", scriptPath).CombinedOutput(); err != nil {
		t.Fatalf("sh -n docs/install.sh failed: %v\n%s", err, string(out))
	}

	modes := []struct {
		name string
		args []string
	}{
		{name: "binary_only", args: nil},
		{name: "hub", args: []string{"hub"}},
		{name: "node", args: []string{"node", "--hub", "http://127.0.0.1:7788", "--code", "TESTCODE"}},
	}

	for _, tc := range modes {
		tc := tc
		t.Run("opt_out_"+tc.name, func(t *testing.T) {
			t.Parallel()
			tmp := t.TempDir()
			homeDir := filepath.Join(tmp, "home")
			homeLocalBin := filepath.Join(homeDir, ".local", "bin")
			binDir := filepath.Join(tmp, "bin")
			mockDir := filepath.Join(tmp, "mock")
			stubBin := filepath.Join(tmp, "calico-stub")
			herdrLog := filepath.Join(tmp, "herdr-calls.log")
			herdrSock := guardInstallTestHerdrLeak(t, tmp, homeDir)
			for _, d := range []string{homeLocalBin, mockDir} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := writeExecFile(stubBin, []byte("#!/bin/sh\necho 'calico v0.0-noherdr-test'\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			// Plant canary herdr scripts in both PATH and ~/.local/bin/herdr:
			// any invocation under CALICO_NO_HERDR=1 must fail this test.
			canaryHerdr := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> %q\nexit 99\n", herdrLog)
			for _, p := range []string{filepath.Join(mockDir, "herdr"), filepath.Join(homeLocalBin, "herdr")} {
				if err := writeExecFile(p, []byte(canaryHerdr), 0o755); err != nil {
					t.Fatal(err)
				}
			}

			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "sh", append([]string{scriptPath}, tc.args...)...)
			cmd.Env = []string{
				"PATH=" + mockDir + ":" + os.Getenv("PATH"),
				"HOME=" + homeDir,
				"HERDR_SOCKET_PATH=" + herdrSock,
				"CALICO_BIN_DIR=" + binDir,
				"CALICO_BINARY=" + stubBin,
				"CALICO_DRY_SERVICE=1",
				"CALICO_NO_HERDR=1",
				"CALICO_NO_OPEN=1",
			}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("install.sh %v failed under CALICO_NO_HERDR=1: %v\n%s", tc.args, err, string(out))
			}
			if b, err := os.ReadFile(herdrLog); err == nil {
				t.Fatalf("CALICO_NO_HERDR=1 must not invoke herdr, but recorded calls:\n%s", string(b))
			}
		})
	}

	for _, envVal := range []string{"", "0"} {
		envVal := envVal
		name := "enabled_when_unset"
		if envVal == "0" {
			name = "enabled_when_zero"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tmp := t.TempDir()
			homeDir := filepath.Join(tmp, "home")
			binDir := filepath.Join(tmp, "bin")
			mockDir := filepath.Join(tmp, "mock")
			stubBin := filepath.Join(tmp, "calico-stub")
			herdrLog := filepath.Join(tmp, "herdr-calls.log")
			herdrSock := guardInstallTestHerdrLeak(t, tmp, homeDir)
			for _, d := range []string{homeDir, mockDir} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := writeExecFile(stubBin, []byte("#!/bin/sh\necho 'calico v0.0-herdr-on-test'\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			stubHerdr := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> %q\nif [ \"${1:-}\" = \"status\" ]; then echo 'status: running'; fi\nexit 0\n", herdrLog)
			if err := writeExecFile(filepath.Join(mockDir, "herdr"), []byte(stubHerdr), 0o755); err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "sh", scriptPath, "hub")
			env := []string{
				"PATH=" + mockDir + ":" + os.Getenv("PATH"),
				"HOME=" + homeDir,
				"HERDR_SOCKET_PATH=" + herdrSock,
				"CALICO_BIN_DIR=" + binDir,
				"CALICO_BINARY=" + stubBin,
				"CALICO_DRY_SERVICE=1",
				"CALICO_NO_INTEGRATION=1",
				"CALICO_NO_OPEN=1",
			}
			if envVal != "" {
				env = append(env, "CALICO_NO_HERDR="+envVal)
			}
			cmd.Env = env
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("install.sh hub failed with CALICO_NO_HERDR=%q: %v\n%s", envVal, err, string(out))
			}
			calls, err := os.ReadFile(herdrLog)
			if err != nil {
				t.Fatalf("expected check_herdr to invoke herdr when CALICO_NO_HERDR=%q: %v", envVal, err)
			}
			if !strings.Contains(string(calls), "status") {
				t.Fatalf("expected herdr status probe when CALICO_NO_HERDR=%q, got calls:\n%s", envVal, string(calls))
			}
		})
	}
}

// TestInstallScriptHerdrSystemdScopeGuard ensures docs/install.sh does not
// race ahead with a bare `nohup herdr server &` on Linux hosts that have a
// reachable systemd user session (so Calico launches herdr inside its
// memory-guarded transient scope), while keeping the fallback when no user
// systemd session is available.
func TestInstallScriptHerdrSystemdScopeGuard(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("Linux systemd scope guard test")
	}
	scriptPath, err := filepath.Abs(filepath.Join("..", "..", "docs", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sh", "-n", scriptPath).CombinedOutput(); err != nil {
		t.Fatalf("sh -n docs/install.sh failed: %v\n%s", err, string(out))
	}

	runCase := func(t *testing.T, systemdOK bool) (outStr, herdrCalls string) {
		t.Helper()
		tmp := t.TempDir()
		homeDir := filepath.Join(tmp, "home")
		binDir := filepath.Join(tmp, "bin")
		mockDir := filepath.Join(tmp, "mock")
		stubBin := filepath.Join(tmp, "calico-stub")
		herdrLog := filepath.Join(tmp, "herdr-calls.log")
		herdrSock := guardInstallTestHerdrLeak(t, tmp, homeDir)
		for _, d := range []string{homeDir, mockDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := writeExecFile(stubBin, []byte("#!/bin/sh\necho 'calico v0.4.3-test'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		systemctlExit := "1"
		if systemdOK {
			systemctlExit = "0"
		}
		if err := writeExecFile(filepath.Join(mockDir, "systemctl"), []byte("#!/bin/sh\nexit "+systemctlExit+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := writeExecFile(filepath.Join(mockDir, "sleep"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		stubHerdr := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> %q
case "${1:-}" in
  --version) echo "herdr 0.9.5" ;;
  status) echo "status: stopped" ;;
esac
exit 0
`, herdrLog)
		if err := writeExecFile(filepath.Join(mockDir, "herdr"), []byte(stubHerdr), 0o755); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "sh", scriptPath, "hub")
		cmd.Env = []string{
			"PATH=" + mockDir + ":" + os.Getenv("PATH"),
			"HOME=" + homeDir,
			"HERDR_SOCKET_PATH=" + herdrSock,
			"CALICO_BIN_DIR=" + binDir,
			"CALICO_BINARY=" + stubBin,
			"CALICO_DRY_SERVICE=1",
			"CALICO_NO_INTEGRATION=1",
			"CALICO_NO_OPEN=1",
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("install.sh hub failed: %v\n%s", err, string(out))
		}
		b, _ := os.ReadFile(herdrLog)
		return string(out), string(b)
	}

	t.Run("linux_with_systemd_user_skips_bare_herdr_server", func(t *testing.T) {
		t.Parallel()
		out, calls := runCase(t, true)
		if strings.Contains(calls, "server") {
			t.Fatalf("install.sh must not spawn bare `herdr server` when user systemd is available; calls:\n%s", calls)
		}
		if !strings.Contains(out, "systemd scope") {
			t.Fatalf("expected systemd scope deferral message in output:\n%s", out)
		}
	})

	t.Run("linux_without_systemd_user_keeps_herdr_server_fallback", func(t *testing.T) {
		t.Parallel()
		_, calls := runCase(t, false)
		if !strings.Contains(calls, "server") {
			t.Fatalf("expected bare `herdr server` fallback when user systemd is unavailable; calls:\n%s", calls)
		}
	})
}

func TestInstallScriptDarwinWorkingDirectoryAndCodeSign(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("POSIX shell test")
	}
	scriptPath, err := filepath.Abs(filepath.Join("..", "..", "docs", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sh", "-n", scriptPath).CombinedOutput(); err != nil {
		t.Fatalf("sh -n docs/install.sh failed: %v\n%s", err, string(out))
	}

	writeDarwinUname := func(t *testing.T, mockDir string) {
		t.Helper()
		unameStub := "#!/bin/sh\ncase \"${1:-}\" in\n  -s) echo Darwin ;;\n  -m) echo arm64 ;;\n  *) echo Darwin ;;\nesac\n"
		if err := writeExecFile(filepath.Join(mockDir, "uname"), []byte(unameStub), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("darwin_node_plist_working_directory_is_dot_calico_and_created", func(t *testing.T) {
		t.Parallel()
		tmp := t.TempDir()
		homeDir := filepath.Join(tmp, "home")
		binDir := filepath.Join(tmp, "bin")
		mockDir := filepath.Join(tmp, "mock")
		stubBin := filepath.Join(tmp, "calico-stub")
		herdrSock := guardInstallTestHerdrLeak(t, tmp, homeDir)
		for _, d := range []string{homeDir, mockDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := writeExecFile(stubBin, []byte("#!/bin/sh\necho 'calico v0.4.8-test'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeDarwinUname(t, mockDir)
		// Mock launchctl so non-dry `install.sh node` writes plist & creates WorkingDirectory.
		launchctlStub := "#!/bin/sh\nif [ \"${1:-}\" = \"print\" ]; then exit 113; fi\nexit 0\n"
		if err := writeExecFile(filepath.Join(mockDir, "launchctl"), []byte(launchctlStub), 0o755); err != nil {
			t.Fatal(err)
		}

		// Dry-run node plist (with --code so node.json isn't required yet; stub handles `--pair-only`).
		wantWorkDirTag := "<key>WorkingDirectory</key><string>" + filepath.Join(homeDir, ".calico") + "</string>"
		wrongWorkDirTag := "<key>WorkingDirectory</key><string>" + homeDir + "</string>"

		nodeArgs := []string{scriptPath, "node", "--hub", "http://127.0.0.1:7788", "--code", "TESTCODE"}

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		dryCmd := exec.CommandContext(ctx, "sh", nodeArgs...)
		dryCmd.Env = []string{
			"PATH=" + mockDir + ":" + os.Getenv("PATH"),
			"HOME=" + homeDir,
			"HERDR_SOCKET_PATH=" + herdrSock,
			"CALICO_BIN_DIR=" + binDir,
			"CALICO_BINARY=" + stubBin,
			"CALICO_DRY_SERVICE=1",
			"CALICO_NO_HERDR=1",
			"CALICO_NO_OPEN=1",
		}
		dryOut, err := dryCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("dry darwin node install.sh failed: %v\n%s", err, string(dryOut))
		}
		if !strings.Contains(string(dryOut), wantWorkDirTag) {
			t.Fatalf("dry node plist missing %q:\n%s", wantWorkDirTag, string(dryOut))
		}
		if strings.Contains(string(dryOut), wrongWorkDirTag) {
			t.Fatalf("dry node plist still uses $HOME WorkingDirectory:\n%s", string(dryOut))
		}

		// Full darwin node service install must create $HOME/.calico and write the narrowed plist.
		calicoDir := filepath.Join(homeDir, ".calico")
		if _, err := os.Stat(calicoDir); err == nil {
			t.Fatalf("expected %s to not exist before non-dry install", calicoDir)
		}
		fullCmd := exec.CommandContext(ctx, "sh", nodeArgs...)
		fullCmd.Env = []string{
			"PATH=" + mockDir + ":" + os.Getenv("PATH"),
			"HOME=" + homeDir,
			"HERDR_SOCKET_PATH=" + herdrSock,
			"CALICO_BIN_DIR=" + binDir,
			"CALICO_BINARY=" + stubBin,
			"CALICO_NO_HERDR=1",
			"CALICO_NO_OPEN=1",
		}
		fullOut, err := fullCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("full darwin node install.sh failed: %v\n%s", err, string(fullOut))
		}
		fi, err := os.Stat(calicoDir)
		if err != nil || !fi.IsDir() {
			t.Fatalf("expected %s directory to be created by install.sh, stat err=%v", calicoDir, err)
		}
		plistBytes, err := os.ReadFile(filepath.Join(homeDir, "Library", "LaunchAgents", "com.calico.node.plist"))
		if err != nil {
			t.Fatalf("read node plist: %v", err)
		}
		if !strings.Contains(string(plistBytes), wantWorkDirTag) {
			t.Fatalf("written node plist missing %q:\n%s", wantWorkDirTag, string(plistBytes))
		}
	})

	t.Run("darwin_codesign_cert_chain_preserved_before_replace", func(t *testing.T) {
		t.Parallel()
		tmp := t.TempDir()
		homeDir := filepath.Join(tmp, "home")
		binDir := filepath.Join(tmp, "bin")
		mockDir := filepath.Join(tmp, "mock")
		stubBin := filepath.Join(tmp, "calico-new")
		csLog := filepath.Join(tmp, "codesign.log")
		herdrSock := guardInstallTestHerdrLeak(t, tmp, homeDir)
		for _, d := range []string{homeDir, binDir, mockDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		oldContent := "#!/bin/sh\necho 'calico v0.4.6-old'\n"
		newContent := "#!/bin/sh\necho 'calico v0.4.8-new'\n"
		targetBin := filepath.Join(binDir, "calico")
		if err := writeExecFile(targetBin, []byte(oldContent), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := writeExecFile(stubBin, []byte(newContent), 0o755); err != nil {
			t.Fatal(err)
		}
		writeDarwinUname(t, mockDir)

		// Mock codesign: -dvv writes metadata to stderr (matching macOS); --force --sign
		// verifies targetBin is still the old binary (re-sign occurs before mv -f).
		codesignStub := fmt.Sprintf(`#!/bin/sh
set -eu
for a in "$@"; do printf '[%%s]' "${a}"; done >> %q
printf '\n' >> %q
if [ "${1:-}" = "-dvv" ]; then
  cat >&2 <<'EOF'
Executable=%s
Identifier=com.calico.node
Signature size=4781
Authority=Calico Local Sign
Authority=Local Root CA
EOF
  exit 0
fi
if ! grep -q 'v0.4.6-old' %q; then
  echo "target already overwritten before codesign!" >&2
  exit 99
fi
exit 0
`, csLog, csLog, targetBin, targetBin)
		if err := writeExecFile(filepath.Join(mockDir, "codesign"), []byte(codesignStub), 0o755); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "sh", scriptPath)
		cmd.Env = []string{
			"PATH=" + mockDir + ":" + os.Getenv("PATH"),
			"HOME=" + homeDir,
			"HERDR_SOCKET_PATH=" + herdrSock,
			"CALICO_BIN_DIR=" + binDir,
			"CALICO_BINARY=" + stubBin,
			"CALICO_NO_HERDR=1",
			"CALICO_NO_OPEN=1",
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("darwin install.sh with codesign failed: %v\n%s", err, string(out))
		}
		callsBytes, err := os.ReadFile(csLog)
		if err != nil {
			t.Fatalf("read codesign log: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(string(callsBytes)), "\n")
		if len(lines) != 2 {
			t.Fatalf("expected 2 codesign calls (-dvv + --force --sign), got %d:\n%s", len(lines), string(callsBytes))
		}
		if lines[0] != "[-dvv]["+targetBin+"]" {
			t.Fatalf("call 1 = %q, want %q", lines[0], "[-dvv]["+targetBin+"]")
		}
		wantPrefix := "[--force][--sign][Calico Local Sign][--identifier][com.calico.node]["
		if !strings.HasPrefix(lines[1], wantPrefix) {
			t.Fatalf("call 2 = %q, want prefix %q", lines[1], wantPrefix)
		}
		if strings.Contains(lines[1], "Local Root CA") {
			t.Fatalf("must only use first leaf Authority, got %q", lines[1])
		}
		if got, _ := os.ReadFile(targetBin); string(got) != newContent {
			t.Fatalf("target binary not replaced after codesign: %q", string(got))
		}
	})

	t.Run("darwin_codesign_adhoc_skips_resign", func(t *testing.T) {
		t.Parallel()
		tmp := t.TempDir()
		homeDir := filepath.Join(tmp, "home")
		binDir := filepath.Join(tmp, "bin")
		mockDir := filepath.Join(tmp, "mock")
		stubBin := filepath.Join(tmp, "calico-new")
		csLog := filepath.Join(tmp, "codesign.log")
		herdrSock := guardInstallTestHerdrLeak(t, tmp, homeDir)
		for _, d := range []string{homeDir, binDir, mockDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		targetBin := filepath.Join(binDir, "calico")
		newContent := "#!/bin/sh\necho 'calico v0.4.8-adhoc'\n"
		if err := writeExecFile(targetBin, []byte("#!/bin/sh\necho 'calico v0.4.6-old'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := writeExecFile(stubBin, []byte(newContent), 0o755); err != nil {
			t.Fatal(err)
		}
		writeDarwinUname(t, mockDir)

		codesignStub := fmt.Sprintf(`#!/bin/sh
set -eu
printf '%%s\n' "$*" >> %q
if [ "${1:-}" = "-dvv" ]; then
  printf 'Identifier=calico-adhoc\nSignature=adhoc\n' >&2
  exit 0
fi
echo "must not re-sign adhoc binary" >&2
exit 99
`, csLog)
		if err := writeExecFile(filepath.Join(mockDir, "codesign"), []byte(codesignStub), 0o755); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "sh", scriptPath)
		cmd.Env = []string{
			"PATH=" + mockDir + ":" + os.Getenv("PATH"),
			"HOME=" + homeDir,
			"HERDR_SOCKET_PATH=" + herdrSock,
			"CALICO_BIN_DIR=" + binDir,
			"CALICO_BINARY=" + stubBin,
			"CALICO_NO_HERDR=1",
			"CALICO_NO_OPEN=1",
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("darwin install.sh adhoc failed: %v\n%s", err, string(out))
		}
		callsBytes, err := os.ReadFile(csLog)
		if err != nil {
			t.Fatalf("read codesign log: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(string(callsBytes)), "\n")
		if len(lines) != 1 || lines[0] != "-dvv "+targetBin {
			t.Fatalf("adhoc binary should only inspect -dvv and never re-sign; calls:\n%s", string(callsBytes))
		}
		if got, _ := os.ReadFile(targetBin); string(got) != newContent {
			t.Fatalf("target binary not replaced for adhoc: %q", string(got))
		}
	})

	t.Run("darwin_codesign_failure_aborts_without_overwriting_existing_binary", func(t *testing.T) {
		t.Parallel()
		tmp := t.TempDir()
		homeDir := filepath.Join(tmp, "home")
		binDir := filepath.Join(tmp, "bin")
		mockDir := filepath.Join(tmp, "mock")
		stubBin := filepath.Join(tmp, "calico-new")
		herdrSock := guardInstallTestHerdrLeak(t, tmp, homeDir)
		for _, d := range []string{homeDir, binDir, mockDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		oldContent := "#!/bin/sh\necho 'calico v0.4.6-signed'\n"
		targetBin := filepath.Join(binDir, "calico")
		if err := writeExecFile(targetBin, []byte(oldContent), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := writeExecFile(stubBin, []byte("#!/bin/sh\necho 'calico v0.4.8-new'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeDarwinUname(t, mockDir)

		codesignStub := `#!/bin/sh
if [ "${1:-}" = "-dvv" ]; then
  printf 'Identifier=com.calico.cli\nAuthority=Calico Local Sign\n' >&2
  exit 0
fi
echo "errSecInternalComponent: User interaction is not allowed." >&2
exit 1
`
		if err := writeExecFile(filepath.Join(mockDir, "codesign"), []byte(codesignStub), 0o755); err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "sh", scriptPath)
		cmd.Env = []string{
			"PATH=" + mockDir + ":" + os.Getenv("PATH"),
			"HOME=" + homeDir,
			"HERDR_SOCKET_PATH=" + herdrSock,
			"CALICO_BIN_DIR=" + binDir,
			"CALICO_BINARY=" + stubBin,
			"CALICO_NO_HERDR=1",
			"CALICO_NO_OPEN=1",
		}
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected non-zero exit when codesign fails; output:\n%s", string(out))
		}
		for _, want := range []string{"重签新版本失败", "Calico Local Sign", "User interaction is not allowed", "已中止覆盖"} {
			if !strings.Contains(string(out), want) {
				t.Fatalf("failure output missing %q:\n%s", want, string(out))
			}
		}
		if got, _ := os.ReadFile(targetBin); string(got) != oldContent {
			t.Fatalf("existing signed binary was overwritten on codesign failure: %q", string(got))
		}
		if _, err := os.Stat(targetBin + ".new"); !os.IsNotExist(err) {
			t.Fatalf("leftover %s.new should not exist after codesign failure", targetBin)
		}
	})
}
