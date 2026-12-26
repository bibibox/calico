package calico

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// startIsolatedTestGuard is a reusable test helper that launches cmdName with
// args under Calico's cross-platform parent-death guard (`_herdr-guard`),
// registers automatic t.Cleanup teardown, and verifies zero leftover processes.
func startIsolatedTestGuard(t *testing.T, workDir, socket string, cmdName string, args ...string) *managedHerdrGuard {
	t.Helper()
	tracker := newHerdrGuardTracker()
	g, err := startManagedIsolatedHerdr(cmdName, workDir, socket, args, tracker)
	if err != nil {
		t.Fatalf("startIsolatedTestGuard(%s): %v", cmdName, err)
	}
	t.Cleanup(func() {
		_ = tracker.Close()
	})
	return g
}

// newIsolatedTestHerdr constructs a Herdr client explicitly configured for
// isolated lifecycle management inside t.TempDir() and registers t.Cleanup
// to tear down any supervised isolated herdr process it spawned.
func newIsolatedTestHerdr(t *testing.T, calicoHome, sock string) *Herdr {
	t.Helper()
	if sock == "" {
		sock = filepath.Join(calicoHome, "herdr.sock")
	}
	h := newHerdrWithOptions(sock, "isolated-test-hub", calicoHome, herdrOptions{
		CalicoHome: calicoHome,
		Isolated:   true,
	})
	t.Cleanup(func() {
		_ = h.Close()
	})
	return h
}

func TestResolveHerdrLifecycleMode(t *testing.T) {
	home := "/home/demo-user"
	prodSock := filepath.Join(home, ".config", "herdr", "herdr.sock")
	prodHome := filepath.Join(home, ".calico")

	cases := []struct {
		name         string
		socket       string
		calicoHome   string
		isolatedFlag bool
		envLifecycle string
		envIsolated  string
		want         herdrLifecycleMode
	}{
		{
			name:       "production_default_paths_stay_persistent",
			socket:     prodSock,
			calicoHome: prodHome,
			want:       herdrLifecyclePersistent,
		},
		{
			name:         "production_default_socket_protected_even_with_isolated_flag",
			socket:       prodSock,
			calicoHome:   "/tmp/isolated-calico",
			isolatedFlag: true,
			envIsolated:  "1",
			want:         herdrLifecyclePersistent,
		},
		{
			name:       "tmp_socket_auto_isolated",
			socket:     "/tmp/calico-qa-123/herdr.sock",
			calicoHome: "/tmp/calico-qa-123",
			want:       herdrLifecycleIsolated,
		},
		{
			name:       "macos_var_folders_socket_auto_isolated",
			socket:     "/var/folders/ab/cdefg/T/calico-qa/herdr.sock",
			calicoHome: prodHome,
			want:       herdrLifecycleIsolated,
		},
		{
			name:       "private_tmp_socket_auto_isolated",
			socket:     "/private/tmp/calico-qa/herdr.sock",
			calicoHome: prodHome,
			want:       herdrLifecycleIsolated,
		},
		{
			name:       "tmp_calico_home_with_custom_non_default_socket_auto_isolated",
			socket:     "/home/demo-user/custom-qa/herdr.sock",
			calicoHome: "/tmp/calico-qa-home",
			want:       herdrLifecycleIsolated,
		},
		{
			name:       "tmp_prefix_trap_is_not_temp",
			socket:     "/tmpdata/herdr.sock",
			calicoHome: "/tmpdata/calico",
			want:       herdrLifecyclePersistent,
		},
		{
			name:       "custom_non_temp_second_hub_stays_persistent",
			socket:     "/home/demo-user/.config/herdr-work/herdr.sock",
			calicoHome: "/home/demo-user/.calico-work",
			want:       herdrLifecyclePersistent,
		},
		{
			name:         "explicit_isolated_flag_on_custom_non_temp_socket",
			socket:       "/home/demo-user/qa-sandbox/herdr.sock",
			calicoHome:   "/home/demo-user/qa-sandbox",
			isolatedFlag: true,
			want:         herdrLifecycleIsolated,
		},
		{
			name:        "explicit_env_isolated_on_custom_non_temp_socket",
			socket:      "/home/demo-user/qa-sandbox/herdr.sock",
			calicoHome:  "/home/demo-user/qa-sandbox",
			envIsolated: "true",
			want:        herdrLifecycleIsolated,
		},
		{
			name:         "explicit_env_persistent_overrides_tmp_socket",
			socket:       "/tmp/intentional-daemon/herdr.sock",
			calicoHome:   "/tmp/intentional-daemon",
			isolatedFlag: true,
			envLifecycle: "persistent",
			want:         herdrLifecyclePersistent,
		},
		{
			name:         "explicit_env_ephemeral_enables_isolated",
			socket:       "/home/demo-user/custom/herdr.sock",
			calicoHome:   "/home/demo-user/custom",
			envLifecycle: "ephemeral",
			want:         herdrLifecycleIsolated,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubHerdrLaunchHooks(t)
			herdrUserHomeDir = func() (string, error) { return home, nil }
			herdrGetenv = func(k string) string {
				switch k {
				case herdrLifecycleEnv:
					return tc.envLifecycle
				case calicoIsolatedEnv:
					return tc.envIsolated
				default:
					return ""
				}
			}
			got := resolveHerdrLifecycleMode(tc.socket, tc.calicoHome, home, tc.isolatedFlag)
			if got != tc.want {
				t.Fatalf("resolveHerdrLifecycleMode(%q, %q, isolated=%v) = %s, want %s", tc.socket, tc.calicoHome, tc.isolatedFlag, got, tc.want)
			}
		})
	}
}

func TestProcTreeParsersCrossPlatform(t *testing.T) {
	t.Run("linux_proc_stat_with_spaces_and_parens", func(t *testing.T) {
		raw := "4321 (herdr (worker) srv) S 1000 4321 4321 0 -1 4194304\n"
		pid, ppid, pgrp, state, ok := parseLinuxProcStat(raw)
		if !ok || pid != 4321 || ppid != 1000 || pgrp != 4321 || state != 'S' {
			t.Fatalf("parseLinuxProcStat = (%d, %d, %d, %q, %v), want (4321, 1000, 4321, 'S', true)", pid, ppid, pgrp, state, ok)
		}
	})

	t.Run("darwin_ps_table_and_descendant_bfs", func(t *testing.T) {
		raw := strings.Join([]string{
			"   1    0    1 Ss",
			" 100    1  100 S",
			" 200  100  200 S",
			" 201  200  201 Ss",
			" 202  201  201 S+",
			" 203  200  200 Z",
			" 300    1  300 S",
		}, "\n")
		entries := parsePSProcTable(raw)
		desc := descendantsFromTable(100, entries)
		gotPIDs := map[int]bool{}
		for _, d := range desc {
			gotPIDs[d.PID] = true
		}
		if len(desc) != 3 || !gotPIDs[200] || !gotPIDs[201] || !gotPIDs[202] || gotPIDs[203] || gotPIDs[300] {
			t.Fatalf("descendantsFromTable(100) = %+v, want PIDs {200, 201, 202}", desc)
		}
	})
}

func TestStartIsolatedHerdrServerNeverUsesSystemdOrSetsid(t *testing.T) {
	t.Setenv("HERDR_CONFIG_PATH", "")
	stubHerdrLaunchHooks(t)
	tmp := t.TempDir()
	sock := filepath.Join(tmp, "herdr.sock")
	fakeBin := filepath.Join(tmp, "herdr")

	herdrGOOS = "linux"
	herdrUserHomeDir = func() (string, error) { return tmp, nil }
	herdrFindBin = func(name, h string) string { return fakeBin }
	herdrLookPath = func(file string) (string, error) {
		t.Fatalf("isolated herdr must never probe systemd-run / %q", file)
		return "", exec.ErrNotFound
	}
	herdrSystemdUserReachable = func() bool {
		t.Fatal("isolated herdr must never probe systemd user session")
		return true
	}

	var captured *exec.Cmd
	waitCh := make(chan struct{})
	waitDone := make(chan struct{})
	herdrStartCmd = func(cmd *exec.Cmd) error {
		captured = cmd
		return nil
	}
	herdrWaitCmd = func(cmd *exec.Cmd) error {
		<-waitCh
		close(waitDone)
		return nil
	}
	var releaseOnce sync.Once
	releaseWait := func() {
		releaseOnce.Do(func() {
			close(waitCh)
		})
	}
	t.Cleanup(releaseWait)

	tracker := newHerdrGuardTracker()
	ok := startHerdrServerWithReq(herdrStartRequest{
		Socket:     sock,
		CalicoHome: tmp,
		UserHome:   tmp,
		Mode:       herdrLifecycleIsolated,
		Tracker:    tracker,
	})
	if !ok {
		t.Fatal("startHerdrServerWithReq(isolated) = false, want true")
	}
	if captured == nil {
		t.Fatal("expected isolated herdr command to be launched")
	}
	if len(captured.Args) < 4 || captured.Args[1] != "_herdr-guard" {
		t.Fatalf("expected _herdr-guard wrapper command, got Args=%v", captured.Args)
	}
	if captured.SysProcAttr == nil || !captured.SysProcAttr.Setpgid || captured.SysProcAttr.Setsid {
		t.Fatalf("expected Setpgid=true and Setsid=false, got %+v", captured.SysProcAttr)
	}
	if len(captured.ExtraFiles) != 1 {
		t.Fatalf("expected 1 parent lifecycle pipe ExtraFile, got %d", len(captured.ExtraFiles))
	}
	var gotSockEnv, gotCfgEnv string
	for _, kv := range captured.Env {
		if v, ok := strings.CutPrefix(kv, "HERDR_SOCKET_PATH="); ok {
			gotSockEnv = v
		}
		if v, ok := strings.CutPrefix(kv, "HERDR_CONFIG_PATH="); ok {
			gotCfgEnv = v
		}
	}
	if gotSockEnv != sock {
		t.Fatalf("HERDR_SOCKET_PATH = %q, want %q", gotSockEnv, sock)
	}
	if gotCfgEnv == "" {
		t.Fatal("expected isolated HERDR_CONFIG_PATH to be generated")
	}
	cfgRaw, err := os.ReadFile(gotCfgEnv)
	if err != nil {
		t.Fatalf("read isolated herdr config %s: %v", gotCfgEnv, err)
	}
	if !strings.Contains(string(cfgRaw), "resume_agents_on_restore = false") {
		t.Fatalf("isolated herdr config missing resume_agents_on_restore=false:\n%s", string(cfgRaw))
	}
	releaseWait()
	<-waitDone
	_ = tracker.Close()
}

func waitForPIDsFile(t *testing.T, path string, wantCount int, timeout time.Duration) []int {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		if err == nil {
			var pids []int
			for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				if p, err := strconv.Atoi(line); err == nil && p > 1 {
					pids = append(pids, p)
				}
			}
			if len(pids) >= wantCount {
				return pids
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	raw, _ := os.ReadFile(path)
	t.Fatalf("timed out waiting for %d PIDs in %s (got %q)", wantCount, path, string(raw))
	return nil
}

// The guard waits for every process below it to end, so listing them leaves out
// what it runs to list them, gone by the time it answers.
func TestListDescendantProcsLeavesItselfOut(t *testing.T) {
	child := exec.Command("sleep", "60")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { child.Process.Kill(); child.Wait() })
	var procs []procTreeEntry
	for range 20 { // a list may also catch some other test's process as it ends
		procs = listDescendantProcs(os.Getpid())
		if !slices.ContainsFunc(procs, func(p procTreeEntry) bool { return p.PID == child.Process.Pid }) {
			t.Fatalf("the child %d isn't listed: %+v", child.Process.Pid, procs)
		}
		if !slices.ContainsFunc(procs, func(p procTreeEntry) bool { return !processAlive(p.PID) }) {
			return
		}
	}
	t.Fatalf("every list has a process that is gone: %+v", procs)
}

func waitProcessDead(t *testing.T, label string, pid int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return
		}
		// On Linux, a zombie owned by another still-reaping parent may exist
		// briefly; treat Z/X as dead only if already exited, otherwise wait
		// until fully reaped.
		if runtime.GOOS == "linux" {
			if raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat")); err == nil {
				if _, _, _, st, ok := parseLinuxProcStat(string(raw)); ok && (st == 'Z' || st == 'X' || st == 'x') {
					time.Sleep(25 * time.Millisecond)
					continue
				}
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("orphan leak: %s (pid=%d) is still alive after %v", label, pid, timeout)
}

func waitPathRemoved(t *testing.T, label, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	_, err := os.Stat(path)
	t.Fatalf("expected %s (%s) removed after %v, stat err=%v", label, path, timeout, err)
}

// TestIsolatedHerdrParentSIGKILLReapsProcessTree exercises the real OS process
// tree end-to-end: a parent subprocess launches `_herdr-guard`, which starts a
// fake `herdr server` that creates a Unix socket, a regular child, AND a
// detached setsid() grandchild that traps and ignores SIGTERM. Sending SIGKILL
// (kill -9) to the parent must immediately trigger pipe-EOF teardown and reap
// the guard, fake herdr, child, setsid grandchild, and stale socket to zero.
func TestIsolatedHerdrParentSIGKILLReapsProcessTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix process tree supervision test")
	}
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}

	tmp := isolatedSocketDir(t)
	sockPath := filepath.Join(tmp, "herdr.sock")
	pidFile := filepath.Join(tmp, "tree.pids")
	guardExe := resolveGuardExecutable()
	if guardExe == "" {
		t.Fatal("resolveGuardExecutable returned empty path")
	}

	// Fake herdr server: binds Unix socket, spawns a normal child and a
	// setsid() grandchild that ignores SIGTERM (simulating a detached coding
	// agent inside a PTY that survives SIGHUP/SIGTERM).
	fakeHerdrScript := filepath.Join(tmp, "fake-herdr.py")
	fakeHerdrCode := `import os, signal, socket, subprocess, sys, time
sock_path = os.environ["HERDR_SOCKET_PATH"]
pid_file = sys.argv[1]
try:
    os.unlink(sock_path)
except FileNotFoundError:
    pass
srv = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
srv.bind(sock_path)
srv.listen(5)

# Normal child in same process group
child = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(120)"])
# Detached setsid() grandchild ignoring SIGTERM
grandchild = subprocess.Popen(
    [sys.executable, "-c", "import signal, time; signal.signal(signal.SIGTERM, signal.SIG_IGN); time.sleep(120)"],
    start_new_session=True,
)

with open(pid_file, "a") as f:
    f.write(f"{os.getpid()}\n{child.pid}\n{grandchild.pid}\n")
    f.flush()

def on_term(signum, frame):
    sys.exit(0)
signal.signal(signal.SIGTERM, on_term)
while True:
    time.sleep(0.5)
`
	if err := writeExecFile(fakeHerdrScript, []byte(fakeHerdrCode), 0o755); err != nil {
		t.Fatal(err)
	}

	// Parent simulator: creates a pipe, passes rPipe as fd 3 to `_herdr-guard`,
	// keeps wPipe open, and sleeps until SIGKILLed by the test.
	parentScript := filepath.Join(tmp, "parent.py")
	parentCode := `import os, subprocess, sys, time
guard_exe, sock_path, pid_file, py_bin, fake_herdr = sys.argv[1:6]
r_fd, w_fd = os.pipe()
os.set_inheritable(r_fd, True)
os.set_inheritable(w_fd, False)
env = os.environ.copy()
env["HERDR_SOCKET_PATH"] = sock_path
guard = subprocess.Popen(
    [
        guard_exe, "_herdr-guard",
        "--parent-pid", str(os.getpid()),
        "--pipe-fd", str(r_fd),
        "--socket", sock_path,
        "--cleanup-socket",
        "--grace", "200ms",
        "--kill-timeout", "1500ms",
        "--poll", "100ms",
        "--", py_bin, fake_herdr, pid_file,
    ],
    pass_fds=(r_fd,),
    start_new_session=False,
    preexec_fn=os.setsid,
    env=env,
)
os.close(r_fd)
with open(pid_file + ".guard", "w") as f:
    f.write(f"{os.getpid()}\n{guard.pid}\n")
    f.flush()
while True:
    time.sleep(0.5)
`
	if err := writeExecFile(parentScript, []byte(parentCode), 0o755); err != nil {
		t.Fatal(err)
	}

	parentCmd := exec.Command(py, parentScript, guardExe, sockPath, pidFile, py, fakeHerdrScript)
	if err := parentCmd.Start(); err != nil {
		t.Fatalf("start parent simulator: %v", err)
	}
	parentDone := make(chan error, 1)
	go func() { parentDone <- parentCmd.Wait() }()

	metaPIDs := waitForPIDsFile(t, pidFile+".guard", 2, 5*time.Second)
	parentPID, guardPID := metaPIDs[0], metaPIDs[1]
	treePIDs := waitForPIDsFile(t, pidFile, 3, 5*time.Second)
	herdrPID, childPID, grandchildPID := treePIDs[0], treePIDs[1], treePIDs[2]

	t.Cleanup(func() {
		for _, pid := range []int{parentPID, guardPID, herdrPID, childPID, grandchildPID} {
			_ = signalProcess(pid, syscall.SIGKILL)
		}
	})

	if !canDialUnixSocket(sockPath) {
		t.Fatalf("expected fake herdr socket %s to be listening before parent SIGKILL", sockPath)
	}
	for label, pid := range map[string]int{"parent": parentPID, "guard": guardPID, "herdr": herdrPID, "child": childPID, "grandchild": grandchildPID} {
		if !processAlive(pid) {
			t.Fatalf("expected %s (pid=%d) alive before SIGKILL", label, pid)
		}
	}

	// Hard-kill the parent with SIGKILL (uncatchable, zero cleanup code runs).
	if err := syscall.Kill(parentPID, syscall.SIGKILL); err != nil {
		t.Fatalf("SIGKILL parent %d: %v", parentPID, err)
	}
	<-parentDone

	// Every single descendant (including setsid SIGTERM-ignoring grandchild) and
	// the guard itself must be gone cleanly within seconds.
	waitProcessDead(t, "fake herdr", herdrPID, 5*time.Second)
	waitProcessDead(t, "normal child", childPID, 5*time.Second)
	waitProcessDead(t, "setsid SIGTERM-ignoring grandchild", grandchildPID, 5*time.Second)
	waitProcessDead(t, "herdr guard", guardPID, 5*time.Second)

	if _, err := os.Stat(sockPath); !os.IsNotExist(err) {
		t.Fatalf("expected isolated socket %s removed after parent SIGKILL, stat err=%v", sockPath, err)
	}
}

// TestIsolatedHerdrParentPIDWatchdogWithoutPipe verifies the macOS/fallback
// parent-PID polling watchdog (`--pipe-fd 0 --parent-pid <pid>`): even without
// a pipe fd, killing the parent causes the guard to detect parent death and
// reap its entire child tree.
func TestIsolatedHerdrParentPIDWatchdogWithoutPipe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix parent-PID watchdog test")
	}
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}

	tmp := t.TempDir()
	pidFile := filepath.Join(tmp, "watchdog.pids")
	guardExe := resolveGuardExecutable()

	sleeper := exec.Command(py, "-c", "import time; time.sleep(120)")
	if err := sleeper.Start(); err != nil {
		t.Fatalf("start synthetic parent: %v", err)
	}
	sleeperDone := make(chan error, 1)
	go func() { sleeperDone <- sleeper.Wait() }()
	parentPID := sleeper.Process.Pid
	t.Cleanup(func() { _ = signalProcess(parentPID, syscall.SIGKILL) })

	childCode := `import os, subprocess, sys, time
pid_file = sys.argv[1]
gc = subprocess.Popen([sys.executable, "-c", "import signal, time; signal.signal(signal.SIGTERM, signal.SIG_IGN); time.sleep(120)"], start_new_session=True)
with open(pid_file, "w") as f:
    f.write(f"{os.getpid()}\n{gc.pid}\n")
    f.flush()
while True:
    time.sleep(0.5)
`
	childScript := filepath.Join(tmp, "child.py")
	if err := writeExecFile(childScript, []byte(childCode), 0o755); err != nil {
		t.Fatal(err)
	}

	guardCmd := exec.Command(
		guardExe, "_herdr-guard",
		"--parent-pid", strconv.Itoa(parentPID),
		"--pipe-fd", "0",
		"--grace", "150ms",
		"--kill-timeout", "1500ms",
		"--poll", "50ms",
		"--", py, childScript, pidFile,
	)
	configureHerdrGuardSysProcAttr(guardCmd)
	if err := guardCmd.Start(); err != nil {
		t.Fatalf("start guard: %v", err)
	}
	guardDone := make(chan error, 1)
	go func() { guardDone <- guardCmd.Wait() }()
	guardPID := guardCmd.Process.Pid

	pids := waitForPIDsFile(t, pidFile, 2, 5*time.Second)
	childPID, gcPID := pids[0], pids[1]
	t.Cleanup(func() {
		for _, pid := range []int{guardPID, childPID, gcPID} {
			_ = signalProcess(pid, syscall.SIGKILL)
		}
	})

	// Kill the watched parent with SIGKILL.
	if err := syscall.Kill(parentPID, syscall.SIGKILL); err != nil {
		t.Fatalf("SIGKILL watched parent: %v", err)
	}
	<-sleeperDone

	select {
	case <-guardDone:
	case <-time.After(5 * time.Second):
		t.Fatal("guard did not exit after watched parent died")
	}
	waitProcessDead(t, "watched child", childPID, 3*time.Second)
	waitProcessDead(t, "watched setsid grandchild", gcPID, 3*time.Second)
}

func TestIsolatedTestGuardHelperCleanClose(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix test helper test")
	}
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	tmp := isolatedSocketDir(t)
	sock := filepath.Join(tmp, "helper.sock")
	pidFile := filepath.Join(tmp, "helper.pids")
	script := filepath.Join(tmp, "srv.py")
	code := `import os, socket, sys, time
s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
s.bind(os.environ["HERDR_SOCKET_PATH"])
s.listen(1)
with open(sys.argv[1], "w") as f:
    f.write(f"{os.getpid()}\n")
    f.flush()
while True:
    time.sleep(0.5)
`
	if err := writeExecFile(script, []byte(code), 0o755); err != nil {
		t.Fatal(err)
	}

	g := startIsolatedTestGuard(t, tmp, sock, py, script, pidFile)
	pids := waitForPIDsFile(t, pidFile, 1, 5*time.Second)
	if !canDialUnixSocket(sock) {
		t.Fatalf("expected socket %s reachable", sock)
	}
	if err := g.Close(); err != nil {
		t.Fatalf("guard Close(): %v", err)
	}
	waitProcessDead(t, "helper child", pids[0], 4*time.Second)
	if _, err := os.Stat(sock); !os.IsNotExist(err) {
		t.Fatalf("expected socket %s cleaned up on Close(), err=%v", sock, err)
	}
}

func TestWatchParentPIDCancelsContext(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix parent watcher test")
	}
	sleepBin, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("sleep not found")
	}
	parent := exec.Command(sleepBin, "60")
	if err := parent.Start(); err != nil {
		t.Fatalf("start parent: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- parent.Wait() }()
	t.Cleanup(func() { _ = signalProcess(parent.Process.Pid, syscall.SIGKILL) })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go watchParentPIDInterval(ctx, parent.Process.Pid, 30*time.Millisecond, cancel)

	time.Sleep(80 * time.Millisecond)
	if ctx.Err() != nil {
		t.Fatal("context canceled while parent is still alive")
	}

	_ = syscall.Kill(parent.Process.Pid, syscall.SIGKILL)
	<-done

	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("watchParentPID did not cancel context after parent exited")
	}
}

// ---------------------------------------------------------------- Defense 2 tests

func copySQLiteFile(t *testing.T, src, dst string) {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read %s: %v", src, err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, b, 0o600); err != nil {
		t.Fatalf("write %s: %v", dst, err)
	}
}

func newRecordingMockHerdr(sock, home string, agents []map[string]any, calls *[]string, mu *sync.Mutex) *Herdr {
	h := newHerdr(sock, "test-hub", home)
	h.local.conn = &herdrConn{
		dial: func(ctx context.Context) (net.Conn, error) {
			c1, c2 := net.Pipe()
			go func() {
				defer c2.Close()
				r := bufio.NewReader(c2)
				line, err := r.ReadBytes('\n')
				if err != nil {
					return
				}
				var req struct {
					ID     string         `json:"id"`
					Method string         `json:"method"`
					Params map[string]any `json:"params"`
				}
				_ = json.Unmarshal(line, &req)
				mu.Lock()
				*calls = append(*calls, req.Method)
				mu.Unlock()
				var res any
				switch req.Method {
				case "agent.list":
					res = map[string]any{"agents": agents}
				case "workspace.list":
					res = map[string]any{"workspaces": []any{}}
				case "pane.list":
					res = map[string]any{"panes": []any{}}
				case "pane.process_info":
					res = map[string]any{
						"process_info": map[string]any{
							"pane_id":   "w4:p1",
							"shell_pid": 99999,
							"foreground_processes": []map[string]any{
								{"pid": 99998, "name": "claude", "argv": []string{"claude", "--resume", "sess-bypass"}},
							},
						},
					}
				case "pane.read":
					res = map[string]any{"read": map[string]any{"text": "> ", "revision": 1}}
				default:
					res = map[string]any{"ok": true}
				}
				b, _ := json.Marshal(map[string]any{"id": req.ID, "result": res})
				_, _ = c2.Write(append(b, '\n'))
			}()
			return c1, nil
		},
	}
	return h
}

func seedBoundProductionDB(t *testing.T, prodDir, prodSock string) {
	t.Helper()
	srv := &Server{
		herdr: newHerdr(prodSock, "prod-hub", prodDir),
		token: "tok-prod",
		home:  prodDir,
	}
	sp, err := newSuper(srv, prodDir)
	if err != nil {
		t.Fatalf("newSuper(prod): %v", err)
	}
	now := time.Now().UTC()
	sp.mu.Lock()
	sp.st.Settings.AskPermissions = false
	sp.st.Workers["wk-starting"] = &Worker{
		Name: "wk-starting", Kind: "claude", Cwd: prodDir, Task: "starting job",
		Thread: mainThread, PaneID: "w1:p1", WorkspaceID: "w1", Status: "starting",
		CreatedAt: now.Add(-5 * time.Minute),
	}
	sp.st.Workers["wk-working"] = &Worker{
		Name: "wk-working", Kind: "claude", Cwd: prodDir, Task: "running job",
		Thread: mainThread, PaneID: "w2:p1", WorkspaceID: "w2", Status: "working",
		CreatedAt: now.Add(-10 * time.Minute),
	}
	sp.st.Workers["wk-retrying"] = &Worker{
		Name: "wk-retrying", Kind: "claude", Cwd: prodDir, Task: "retrying job",
		Thread: mainThread, PaneID: "w3:p1", WorkspaceID: "w3", Status: "retrying",
		RetryCount: 1, LastError: "503 service unavailable",
		CreatedAt: now.Add(-10 * time.Minute),
	}
	sp.st.Workers["wk-bypass"] = &Worker{
		Name: "wk-bypass", Kind: "claude", Cwd: prodDir, Task: "idle bypass job",
		Thread: mainThread, PaneID: "w4:p1", WorkspaceID: "w4", Status: "idle",
		Session: "sess-bypass", CreatedAt: now.Add(-10 * time.Minute),
	}
	sp.st.Workers["wk-gone"] = &Worker{
		Name: "wk-gone", Kind: "claude", Cwd: prodDir, Task: "gone job",
		Thread: mainThread, PaneID: "w5:p1", WorkspaceID: "w5", Status: "gone",
		Ended: true, EndedAt: now.Add(-2 * time.Minute), CreatedAt: now.Add(-15 * time.Minute),
	}
	sp.st.Timers = append(sp.st.Timers, &Timer{
		ID: "tm-overdue", Spec: "every 5m", Thread: mainThread,
		Text: "production cron ping", NextRun: now.Add(-time.Minute), Enabled: true,
	})
	sp.st.Triggers = append(sp.st.Triggers, &Trigger{
		ID: "t-old-queued", Source: "chat", Thread: mainThread, From: "you",
		Text: "stale prod prompt", At: now.Add(-time.Minute), Action: "respond", Status: "queued",
	})
	sp.changedLocked()
	sp.mu.Unlock()
	sp.flush()
	_, _ = sp.db.Exec(upsertKVSQL, "agent_names", `{"w2:p1":"wk-working"}`)
	_, _ = sp.db.Exec(upsertKVSQL, activeDreamKVKey, `{"at":"2026-01-01T00:00:00Z","reason":"nightly"}`)
	_, _ = walCheckpoint(sp.db, "TRUNCATE")
	sp.stopSearchBackfill()
	if sp.searchBackfillDone != nil {
		<-sp.searchBackfillDone
	}
	_ = sp.db.Close()
}

func TestHubDBBindingCopiedDBBlocksWorkerRecoveryAndRelaunch(t *testing.T) {
	base := t.TempDir()
	prodDir := filepath.Join(base, "prod-calico")
	prodSock := filepath.Join(base, "prod-herdr.sock")
	if err := os.MkdirAll(prodDir, 0o700); err != nil {
		t.Fatal(err)
	}
	seedBoundProductionDB(t, prodDir, prodSock)

	// Copy production herd.db into a brand-new isolated directory with a different socket.
	isoDir := filepath.Join(base, "isolated-verify")
	isoSock := filepath.Join(isoDir, "herdr.sock")
	copySQLiteFile(t, filepath.Join(prodDir, "herd.db"), filepath.Join(isoDir, "herd.db"))

	var mu sync.Mutex
	var rpcCalls []string
	// Even if the socket happens to report live panes matching historical names,
	// Defense 2 must refuse recovery/relaunch/rename/close for quarantined rows.
	mockAgents := []map[string]any{
		{"name": "wk-bypass", "pane_id": "w4:p1", "agent": "claude", "agent_status": "idle", "interactive_ready": true, "agent_session": map[string]any{"kind": "id", "value": "sess-bypass"}},
		{"name": "wk-retrying", "pane_id": "w3:p1", "agent": "claude", "agent_status": "idle", "interactive_ready": true},
		{"name": "wk-gone", "pane_id": "w5:p1", "agent": "claude", "agent_status": "idle", "interactive_ready": true},
	}

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(origOut) })

	srv := &Server{
		herdr:    newRecordingMockHerdr(isoSock, isoDir, mockAgents, &rpcCalls, &mu),
		token:    "tok-iso",
		home:     isoDir,
		isolated: true,
	}
	sp, err := newSuper(srv, isoDir)
	if err != nil {
		t.Fatalf("newSuper(iso): %v", err)
	}
	t.Cleanup(func() {
		sp.stopSearchBackfill()
		if sp.searchBackfillDone != nil {
			<-sp.searchBackfillDone
		}
		_ = sp.db.Close()
	})
	srv.sup = sp

	if !sp.WorkerRecoveryBlocked() {
		t.Fatal("expected WorkerRecoveryBlocked() == true on copied DB")
	}
	if !strings.Contains(logBuf.String(), "hub db binding guard tripped") || !strings.Contains(logBuf.String(), "--adopt") {
		t.Fatalf("expected clear warning log mentioning guard and --adopt, got:\n%s", logBuf.String())
	}

	// Verify stored binding in DB was NOT overwritten.
	savedBinding, ok, err := loadHubDBBinding(sp.db)
	if err != nil || !ok {
		t.Fatalf("loadHubDBBinding: ok=%v err=%v", ok, err)
	}
	if !sameBindingPath(savedBinding.CalicoHome, prodDir) || !sameBindingPath(savedBinding.HerdrSocket, prodSock) {
		t.Fatalf("copied DB binding was unexpectedly overwritten: %+v", savedBinding)
	}

	// Run startup recovery and multiple ticks past workerMissThreshold (3).
	ctx := context.Background()
	sp.recoverActiveDream(ctx)
	sp.recoverStartingWorkers(ctx)
	for i := 0; i < 5; i++ {
		sp.tick(ctx)
	}

	// Zero mutating/launch herdr RPCs must have been executed!
	mu.Lock()
	recorded := append([]string(nil), rpcCalls...)
	mu.Unlock()
	forbidden := map[string]bool{
		"workspace.create": true,
		"workspace.close":  true,
		"agent.start":      true,
		"agent.rename":     true,
		"pane.send_text":   true,
		"pane.send_keys":   true,
	}
	for _, m := range recorded {
		if forbidden[m] {
			t.Fatalf("copied DB triggered forbidden herdr RPC %q (all calls: %v)", m, recorded)
		}
	}

	// Historical workers remain readable in state without being mutated, resurrected,
	// failed, or scheduled for retry; overdue timer and stale queued trigger did not fire.
	sp.mu.Lock()
	if sp.st.Workers["wk-working"].Status != "working" || sp.st.Workers["wk-working"].Ended {
		t.Fatalf("quarantined wk-working was mutated: %+v", sp.st.Workers["wk-working"])
	}
	if sp.st.Workers["wk-starting"].Status != "starting" || sp.st.Workers["wk-starting"].Ended {
		t.Fatalf("quarantined wk-starting was mutated: %+v", sp.st.Workers["wk-starting"])
	}
	if !sp.st.Workers["wk-gone"].Ended || sp.st.Workers["wk-gone"].Status != "gone" {
		t.Fatalf("quarantined wk-gone was resurrected: %+v", sp.st.Workers["wk-gone"])
	}
	if len(sp.workerRetryTimers) != 0 {
		t.Fatalf("quarantined wk-retrying scheduled retry timer: %+v", sp.workerRetryTimers)
	}
	if sp.st.Timers[0].FireCount != 0 {
		t.Fatalf("overdue historical timer fired %d times on copied DB", sp.st.Timers[0].FireCount)
	}
	if len(sp.st.Triggers) != 1 || sp.st.Triggers[0].ID != "t-old-queued" || sp.st.Triggers[0].Status != "queued" {
		t.Fatalf("unexpected trigger mutations on copied DB: %+v", sp.st.Triggers)
	}
	if sp.routerLaunching {
		t.Fatal("router auto-launched on copied DB")
	}
	sp.mu.Unlock()
}

func TestHubDBBindingSamePathSymlinkSocketMismatchLegacyAndAdopt(t *testing.T) {
	base := t.TempDir()
	prodDir := filepath.Join(base, "prod-calico")
	prodSock := filepath.Join(base, "prod-herdr.sock")
	if err := os.MkdirAll(prodDir, 0o700); err != nil {
		t.Fatal(err)
	}
	seedBoundProductionDB(t, prodDir, prodSock)

	t.Run("same_path_via_symlink_matches", func(t *testing.T) {
		linkDir := filepath.Join(base, "prod-link")
		if err := os.Symlink(prodDir, linkDir); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		srv := &Server{
			herdr: newHerdr(prodSock, "prod-hub", linkDir),
			token: "tok",
			home:  linkDir,
		}
		sp, err := newSuper(srv, linkDir)
		if err != nil {
			t.Fatalf("newSuper(symlink): %v", err)
		}
		t.Cleanup(func() {
			sp.stopSearchBackfill()
			if sp.searchBackfillDone != nil {
				<-sp.searchBackfillDone
			}
			_ = sp.db.Close()
		})
		if sp.WorkerRecoveryBlocked() {
			t.Fatalf("expected symlink alias of same path to match, got blocked: %s", sp.WorkerRecoveryBlockReason())
		}
	})

	t.Run("same_dir_different_socket_blocks", func(t *testing.T) {
		altSock := filepath.Join(base, "other-herdr.sock")
		srv := &Server{
			herdr: newHerdr(altSock, "prod-hub", prodDir),
			token: "tok",
			home:  prodDir,
		}
		sp, err := newSuper(srv, prodDir)
		if err != nil {
			t.Fatalf("newSuper(alt-sock): %v", err)
		}
		t.Cleanup(func() {
			sp.stopSearchBackfill()
			if sp.searchBackfillDone != nil {
				<-sp.searchBackfillDone
			}
			_ = sp.db.Close()
		})
		if !sp.WorkerRecoveryBlocked() {
			t.Fatal("expected different HERDR_SOCKET_PATH to block historical worker recovery")
		}
	})

	t.Run("copied_dir_with_same_prod_socket_blocks", func(t *testing.T) {
		cloneDir := filepath.Join(base, "clone-same-sock")
		copySQLiteFile(t, filepath.Join(prodDir, "herd.db"), filepath.Join(cloneDir, "herd.db"))
		srv := &Server{
			herdr: newHerdr(prodSock, "clone-hub", cloneDir),
			token: "tok",
			home:  cloneDir,
		}
		sp, err := newSuper(srv, cloneDir)
		if err != nil {
			t.Fatalf("newSuper(clone-same-sock): %v", err)
		}
		t.Cleanup(func() {
			sp.stopSearchBackfill()
			if sp.searchBackfillDone != nil {
				<-sp.searchBackfillDone
			}
			_ = sp.db.Close()
		})
		if !sp.WorkerRecoveryBlocked() {
			t.Fatal("expected copied CALICO_HOME even with original HERDR_SOCKET_PATH to block worker recovery")
		}
	})

	t.Run("adopt_flag_migrates_binding_persistently", func(t *testing.T) {
		migratedDir := filepath.Join(base, "migrated-calico")
		migratedSock := filepath.Join(migratedDir, "herdr.sock")
		copySQLiteFile(t, filepath.Join(prodDir, "herd.db"), filepath.Join(migratedDir, "herd.db"))

		srv1 := &Server{
			herdr:   newHerdr(migratedSock, "migrated-hub", migratedDir),
			token:   "tok",
			home:    migratedDir,
			adoptDB: true,
		}
		sp1, err := newSuper(srv1, migratedDir)
		if err != nil {
			t.Fatalf("newSuper(adopt): %v", err)
		}
		if sp1.WorkerRecoveryBlocked() {
			t.Fatalf("expected --adopt to allow recovery, got blocked: %s", sp1.WorkerRecoveryBlockReason())
		}
		sp1.stopSearchBackfill()
		if sp1.searchBackfillDone != nil {
			<-sp1.searchBackfillDone
		}
		_ = sp1.db.Close()

		// Subsequent boot without --adopt now matches the adopted binding.
		srv2 := &Server{
			herdr: newHerdr(migratedSock, "migrated-hub", migratedDir),
			token: "tok",
			home:  migratedDir,
		}
		sp2, err := newSuper(srv2, migratedDir)
		if err != nil {
			t.Fatalf("newSuper(post-adopt): %v", err)
		}
		t.Cleanup(func() {
			sp2.stopSearchBackfill()
			if sp2.searchBackfillDone != nil {
				<-sp2.searchBackfillDone
			}
			_ = sp2.db.Close()
		})
		if sp2.WorkerRecoveryBlocked() {
			t.Fatalf("expected post-adopt restart to match cleanly, got blocked: %s", sp2.WorkerRecoveryBlockReason())
		}
	})

	t.Run("legacy_unfingerprinted_db_copied_into_tmp_blocks_until_adopted", func(t *testing.T) {
		legacyDir := filepath.Join(base, "legacy-copy")
		legacySock := filepath.Join(legacyDir, "herdr.sock")
		copySQLiteFile(t, filepath.Join(prodDir, "herd.db"), filepath.Join(legacyDir, "herd.db"))
		// Strip hub_binding to simulate a DB created before this feature existed.
		rawDB, err := openDB(filepath.Join(legacyDir, "herd.db"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rawDB.Exec(`DELETE FROM kv WHERE k = ?`, kvHubBinding); err != nil {
			t.Fatal(err)
		}
		_ = rawDB.Close()

		srv := &Server{
			herdr: newHerdr(legacySock, "legacy-iso", legacyDir),
			token: "tok",
			home:  legacyDir,
		}
		sp, err := newSuper(srv, legacyDir)
		if err != nil {
			t.Fatalf("newSuper(legacy-copy): %v", err)
		}
		if !sp.WorkerRecoveryBlocked() {
			t.Fatal("expected legacy un-fingerprinted DB with active workers copied into temp dir to block recovery")
		}
		sp.stopSearchBackfill()
		if sp.searchBackfillDone != nil {
			<-sp.searchBackfillDone
		}
		_ = sp.db.Close()

		// Explicit CALICO_ADOPT_DB=1 adopts the legacy DB cleanly.
		t.Setenv(calicoAdoptDBEnv, "1")
		srvAdopt := &Server{
			herdr: newHerdr(legacySock, "legacy-iso", legacyDir),
			token: "tok",
			home:  legacyDir,
		}
		spAdopt, err := newSuper(srvAdopt, legacyDir)
		if err != nil {
			t.Fatalf("newSuper(legacy-adopt): %v", err)
		}
		t.Cleanup(func() {
			spAdopt.stopSearchBackfill()
			if spAdopt.searchBackfillDone != nil {
				<-spAdopt.searchBackfillDone
			}
			_ = spAdopt.db.Close()
		})
		if spAdopt.WorkerRecoveryBlocked() {
			t.Fatalf("expected CALICO_ADOPT_DB=1 to adopt legacy DB, got blocked: %s", spAdopt.WorkerRecoveryBlockReason())
		}
	})
}

// t.TempDir includes the test name, which can exceed the Unix socket path
// limit on macOS before the fake herdr even starts.
func isolatedSocketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "hub-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// The compiled Hub reads only CALICO_HOME and never exports the legacy variable.
// Isolate its fallback HOME too, and never inherit host sockets or credentials.
func isolatedServeEnv(tmp, dir string) []string {
	return []string{
		"HOME=" + tmp,
		"CALICO_HOME=" + dir,
		"TMPDIR=" + tmp,
		"PATH=" + filepath.Join(tmp, "bin") + ":/usr/bin:/bin",
	}
}

func buildIsolatedHub(t *testing.T, tmp string) string {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go not in PATH")
	}

	calicoBin := filepath.Join(tmp, "calico")
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	buildCmd := exec.Command(goBin, "build", "-buildvcs=false", "-o", calicoBin, ".")
	buildCmd.Dir = repoRoot
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build calico binary failed: %v\n%s", err, string(out))
	}
	return calicoBin
}

func TestCalicoServeIsolatedRejectsDefaultHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix isolated Hub test")
	}
	tmp := isolatedSocketDir(t)
	bin := buildIsolatedHub(t, tmp)
	live := filepath.Join(tmp, ".calico")
	token := filepath.Join(live, "token")
	if err := os.Mkdir(live, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(token, []byte("unchanged"), 0o600); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(tmp, "alias")
	if err := os.Symlink(live, alias); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(live, "herd.db")
	if err := os.WriteFile(db, []byte("unchanged"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkedDir := func(name string, link func(string, string) error) string {
		t.Helper()
		dir := filepath.Join(tmp, name)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := link(db, filepath.Join(dir, "herd.db")); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	soft, hard := linkedDir("soft", os.Symlink), linkedDir("hard", os.Link)
	scratch := filepath.Join(tmp, "scratch")
	for _, tc := range []struct {
		name string
		env  string
		args []string
	}{
		{"legacy variable only", strings.ToUpper(legacyName) + "_HOME=" + scratch, nil},
		{"explicit default", "CALICO_HOME=" + live, nil},
		{"symlink", "CALICO_HOME=" + alias, nil},
		{"database symlink", "CALICO_HOME=" + soft, nil},
		{"database hard link", "CALICO_HOME=" + hard, nil},
		// An inherited HERDR_SOCKET_PATH is ignored (TestIsolatedSocketAndTmuxEnv).
		{"live socket", "CALICO_HOME=" + scratch, []string{"-socket", filepath.Join(live, "herdr.sock")}},
		{"default herdr socket", "CALICO_HOME=" + scratch, []string{"-socket", defaultHerdrSocket(tmp)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// An invalid address also bounds the test if the early guard regresses.
			cmd := exec.Command(bin, append([]string{"serve", "--isolated", "-addr", "invalid", "-token", "test"}, tc.args...)...)
			cmd.Dir = tmp
			cmd.Env = []string{"HOME=" + tmp, "PATH=/usr/bin:/bin", tc.env}
			if out, err := cmd.CombinedOutput(); err == nil || !bytes.Contains(out, []byte("--isolated requires CALICO_HOME")) {
				t.Fatalf("isolated startup: %v, %s", err, out)
			}
			for _, f := range []string{token, db} {
				if b, err := os.ReadFile(f); err != nil || string(b) != "unchanged" {
					t.Fatalf("isolated startup changed %s", f)
				}
			}
			for dir, want := range map[string]int{live: 2, soft: 1, hard: 1} {
				if entries, err := os.ReadDir(dir); err != nil || len(entries) != want {
					t.Fatalf("unexpected writes to %s: %v, %v", dir, entries, err)
				}
			}
			if _, err := os.Stat(scratch); !os.IsNotExist(err) {
				t.Fatal("startup wrote files before rejecting the configuration")
			}
		})
	}
}

// TestCalicoServeIsolatedEndToEndSIGKILL builds the real `calico` binary into
// a temp directory, boots `calico serve --isolated --exit-with-parent` against
// a fake `herdr` executable in PATH, verifies automatic socket isolation +
// guarded herdr launch, and verifies that SIGKILLing `calico serve` leaves zero
// orphan processes or sockets behind.
func TestCalicoServeIsolatedEndToEndSIGKILL(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix end-to-end process isolation test")
	}
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	tmp := isolatedSocketDir(t)
	calicoBin := buildIsolatedHub(t, tmp)

	fakeBinDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(fakeBinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(tmp, "herdr-e2e.pids")
	herdrLog := filepath.Join(tmp, "herdr-e2e.env")
	fakeHerdr := filepath.Join(fakeBinDir, "herdr")
	fakeHerdrBody := fmt.Sprintf(`#!%s
import json, os, signal, socket, subprocess, sys, time

if len(sys.argv) > 1 and sys.argv[1] == "--version":
    print("herdr 0.9.5")
    sys.exit(0)

sock_path = os.environ["HERDR_SOCKET_PATH"]
cfg_path = os.environ.get("HERDR_CONFIG_PATH", "")
with open(%q, "w") as f:
    f.write(sock_path + "\n" + cfg_path + "\n")
    f.flush()

try:
    os.unlink(sock_path)
except FileNotFoundError:
    pass
srv = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
srv.bind(sock_path)
srv.listen(16)

gc = subprocess.Popen(
    [sys.executable, "-c", "import signal, time; signal.signal(signal.SIGTERM, signal.SIG_IGN); time.sleep(120)"],
    start_new_session=True,
)
with open(%q, "w") as f:
    f.write(f"{os.getpid()}\n{gc.pid}\n")
    f.flush()

def on_term(signum, frame):
    sys.exit(0)
signal.signal(signal.SIGTERM, on_term)

while True:
    conn, _ = srv.accept()
    try:
        line = conn.makefile().readline()
        if not line:
            continue
        req = json.loads(line)
        m = req.get("method", "")
        res = {"agents": []}
        if m == "workspace.list":
            res = {"workspaces": []}
        elif m == "pane.list":
            res = {"panes": []}
        resp = json.dumps({"id": req.get("id", ""), "result": res}) + "\n"
        conn.sendall(resp.encode())
    except Exception:
        pass
    finally:
        conn.close()
`, py, herdrLog, pidFile)
	if err := writeExecFile(fakeHerdr, []byte(fakeHerdrBody), 0o755); err != nil {
		t.Fatal(err)
	}

	calicoHome := filepath.Join(tmp, "calico-home")
	wantSock := filepath.Join(calicoHome, "herdr.sock")

	// Start `calico serve --isolated` WITHOUT setting HERDR_SOCKET_PATH:
	// --isolated must auto-bind the socket inside CALICO_HOME and spawn our
	// fake herdr via `_herdr-guard`.
	var hubOut bytes.Buffer
	hubCmd := exec.Command(calicoBin, "serve", "--isolated", "-addr", "127.0.0.1:0", "-token", "e2e-tok")
	hubCmd.Dir = tmp
	hubCmd.Env = isolatedServeEnv(tmp, calicoHome)
	hubCmd.Stdout = &hubOut
	hubCmd.Stderr = &hubOut

	if err := hubCmd.Start(); err != nil {
		t.Fatalf("start isolated calico serve: %v", err)
	}
	hubDone := make(chan error, 1)
	go func() { hubDone <- hubCmd.Wait() }()
	hubPID := hubCmd.Process.Pid
	t.Cleanup(func() { _ = signalProcess(hubPID, syscall.SIGKILL) })

	// Wait for calico serve to auto-start fake herdr on <CALICO_HOME>/herdr.sock.
	pids := waitForPIDsFile(t, pidFile, 2, 12*time.Second)
	herdrPID, gcPID := pids[0], pids[1]
	t.Cleanup(func() {
		_ = signalProcess(herdrPID, syscall.SIGKILL)
		_ = signalProcess(gcPID, syscall.SIGKILL)
	})

	envInfo, err := os.ReadFile(herdrLog)
	if err != nil {
		t.Fatalf("read herdr env log: %v\nhub output:\n%s", err, hubOut.String())
	}
	lines := strings.Split(strings.TrimSpace(string(envInfo)), "\n")
	if len(lines) < 2 || lines[0] != wantSock {
		t.Fatalf("isolated herdr socket = %q, want %q (cfg=%v)\nhub output:\n%s", lines, wantSock, lines, hubOut.String())
	}
	if !strings.Contains(lines[1], ".calico-isolated-herdr-") {
		t.Fatalf("expected isolated HERDR_CONFIG_PATH, got %q", lines[1])
	}
	if !canDialUnixSocket(wantSock) {
		t.Fatalf("expected isolated socket %s listening", wantSock)
	}

	// Hard-kill calico serve with SIGKILL!
	if err := syscall.Kill(hubPID, syscall.SIGKILL); err != nil {
		t.Fatalf("SIGKILL calico serve: %v", err)
	}
	<-hubDone

	// Both fake herdr and its detached setsid SIGTERM-ignoring grandchild must
	// be reaped automatically with zero orphans and socket/config cleaned up!
	waitProcessDead(t, "e2e isolated herdr", herdrPID, 6*time.Second)
	waitProcessDead(t, "e2e isolated grandchild", gcPID, 6*time.Second)
	waitPathRemoved(t, "isolated socket", wantSock, 3*time.Second)
	waitPathRemoved(t, "isolated herdr config", lines[1], 3*time.Second)
}

// TestCalicoServeIsolatedExitWithParentAndCopiedDB exercises BOTH defenses
// together against a real compiled `calico` binary:
//  1. A copied production herd.db in a temp CALICO_HOME trips Defense 2 and
//     never invokes mutating herdr RPCs (no workspace.create / agent.start).
//  2. SIGKILLing the parent verification script triggers `--exit-with-parent`
//     shutdown of `calico serve`, which destroys `_herdr-guard`, fake `herdr`,
//     and its setsid grandchild to zero.
func TestCalicoServeIsolatedExitWithParentAndCopiedDB(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix end-to-end process isolation test")
	}
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	tmp := isolatedSocketDir(t)
	calicoBin := buildIsolatedHub(t, tmp)

	// Seed a bound production DB and copy it into an isolated temp directory.
	prodDir := filepath.Join(tmp, "prod-home")
	prodSock := filepath.Join(tmp, "prod.sock")
	if err := os.MkdirAll(prodDir, 0o700); err != nil {
		t.Fatal(err)
	}
	seedBoundProductionDB(t, prodDir, prodSock)

	isoDir := filepath.Join(tmp, "iso-home")
	copySQLiteFile(t, filepath.Join(prodDir, "herd.db"), filepath.Join(isoDir, "herd.db"))
	wantSock := filepath.Join(isoDir, "herdr.sock")

	fakeBinDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(fakeBinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	herdrPIDFile := filepath.Join(tmp, "herdr-parent.pids")
	rpcLogFile := filepath.Join(tmp, "herdr-rpcs.log")
	fakeHerdr := filepath.Join(fakeBinDir, "herdr")
	fakeHerdrBody := fmt.Sprintf(`#!%s
import json, os, signal, socket, subprocess, sys, time

if len(sys.argv) > 1 and sys.argv[1] == "--version":
    print("herdr 0.9.5")
    sys.exit(0)

sock_path = os.environ["HERDR_SOCKET_PATH"]
try:
    os.unlink(sock_path)
except FileNotFoundError:
    pass
srv = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
srv.bind(sock_path)
srv.listen(16)

gc = subprocess.Popen(
    [sys.executable, "-c", "import signal, time; signal.signal(signal.SIGTERM, signal.SIG_IGN); time.sleep(120)"],
    start_new_session=True,
)
with open(%q, "w") as f:
    f.write(f"{os.getpid()}\n{gc.pid}\n")
    f.flush()

signal.signal(signal.SIGTERM, lambda s, f: sys.exit(0))

while True:
    conn, _ = srv.accept()
    try:
        line = conn.makefile().readline()
        if not line:
            continue
        req = json.loads(line)
        m = req.get("method", "")
        with open(%q, "a") as rf:
            rf.write(m + "\n")
            rf.flush()
        res = {"agents": []}
        if m == "workspace.list":
            res = {"workspaces": []}
        elif m == "pane.list":
            res = {"panes": []}
        resp = json.dumps({"id": req.get("id", ""), "result": res}) + "\n"
        conn.sendall(resp.encode())
    except Exception:
        pass
    finally:
        conn.close()
`, py, herdrPIDFile, rpcLogFile)
	if err := writeExecFile(fakeHerdr, []byte(fakeHerdrBody), 0o755); err != nil {
		t.Fatal(err)
	}

	// Simulate an automation script that launches `calico serve --isolated --exit-with-parent`
	// WITHOUT installing a cleanup trap, and then gets SIGKILLed.
	hubPIDFile := filepath.Join(tmp, "hub.pids")
	hubLogFile := filepath.Join(tmp, "hub.log")
	scriptPath := filepath.Join(tmp, "verify-script.py")
	scriptBody := fmt.Sprintf(`import os, subprocess, sys, time
logf = open(%q, "w")
hub = subprocess.Popen(
    [%q, "serve", "--isolated", "--exit-with-parent", "-addr", "127.0.0.1:0", "-token", "e2e-tok"],
    stdout=logf,
    stderr=logf,
)
with open(%q, "w") as f:
    f.write(f"{os.getpid()}\n{hub.pid}\n")
    f.flush()
while True:
    time.sleep(0.5)
`, hubLogFile, calicoBin, hubPIDFile)
	if err := writeExecFile(scriptPath, []byte(scriptBody), 0o755); err != nil {
		t.Fatal(err)
	}

	scriptCmd := exec.Command(py, scriptPath)
	scriptCmd.Dir = tmp
	scriptCmd.Env = isolatedServeEnv(tmp, isoDir)
	if err := scriptCmd.Start(); err != nil {
		t.Fatalf("start verify script: %v", err)
	}
	// Register cleanup before either PID file wait, including startup failures.
	t.Cleanup(func() { _ = scriptCmd.Process.Kill() })
	scriptDone := make(chan error, 1)
	go func() { scriptDone <- scriptCmd.Wait() }()

	meta := waitForPIDsFile(t, hubPIDFile, 2, 10*time.Second)
	scriptPID, hubPID := meta[0], meta[1]
	t.Cleanup(func() { _ = signalProcess(hubPID, syscall.SIGKILL) })
	herdrPIDs := waitForPIDsFile(t, herdrPIDFile, 2, 12*time.Second)
	herdrPID, gcPID := herdrPIDs[0], herdrPIDs[1]
	t.Cleanup(func() {
		for _, pid := range []int{herdrPID, gcPID} {
			_ = signalProcess(pid, syscall.SIGKILL)
		}
	})

	// Wait for at least one agent.list RPC tick so Super.Run has executed.
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(rpcLogFile); err == nil && strings.Contains(string(raw), "agent.list") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Verify Defense 2 fired in hub logs and no mutating herdr RPCs occurred.
	hubLogRaw, _ := os.ReadFile(hubLogFile)
	if !strings.Contains(string(hubLogRaw), "hub db binding guard tripped") {
		t.Fatalf("expected hub db binding guard warning in hub log:\n%s", string(hubLogRaw))
	}
	rpcRaw, _ := os.ReadFile(rpcLogFile)
	for _, m := range strings.Split(strings.TrimSpace(string(rpcRaw)), "\n") {
		switch strings.TrimSpace(m) {
		case "workspace.create", "workspace.close", "agent.start", "agent.rename", "pane.send_text":
			t.Fatalf("copied DB triggered forbidden herdr RPC %q (all RPCs:\n%s)", m, string(rpcRaw))
		}
	}

	// Hard-kill the parent script without running any trap.
	if err := syscall.Kill(scriptPID, syscall.SIGKILL); err != nil {
		t.Fatalf("SIGKILL script %d: %v", scriptPID, err)
	}
	<-scriptDone

	// --exit-with-parent must shut down calico serve, which must destroy fake
	// herdr, its setsid grandchild, and clean up the isolated socket!
	waitProcessDead(t, "isolated calico serve", hubPID, 6*time.Second)
	waitProcessDead(t, "isolated fake herdr", herdrPID, 6*time.Second)
	waitProcessDead(t, "isolated setsid grandchild", gcPID, 6*time.Second)
	waitPathRemoved(t, "isolated socket", wantSock, 3*time.Second)
}
