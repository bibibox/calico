package calico

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	// Allow isolated-herdr tests to re-exec the test binary directly as
	// `_herdr-guard` (identical to the production `calico _herdr-guard` path).
	if len(os.Args) > 1 && os.Args[1] == "_herdr-guard" {
		runHerdrGuard(os.Args[2:])
		return
	}
	// macOS caps sockaddr_un paths at 104 bytes. The native TMPDIR
	// (/var/folders/xx/.../T/, ~50 chars) plus t.TempDir's test-name prefix
	// pushes `net.Listen("unix", ...)` paths past it. t.TempDir still creates
	// its own private directory, so a short shared root is safe.
	if runtime.GOOS == "darwin" {
		if err := os.Setenv("TMPDIR", "/tmp"); err != nil {
			fmt.Fprintf(os.Stderr, "set TMPDIR=/tmp: %v\n", err)
			os.Exit(1)
		}
	}
	// Keep unit tests hermetic and fast: never probe real host CLIs (`agy models`),
	// never spawn real host `herdr server` daemons, and skip artificial auth/pair
	// brute-force sleep delays. Dedicated tests (`defaults_test.go`,
	// `herdr_selfheal_test.go`, `isolated_herdr_test.go`) explicitly exercise
	// those paths with stubs or supervised child processes.
	detectInitialSettingsFn = func(_ *Server, home string) Settings {
		return defaultSettings(home)
	}
	startHerdrServerFn = func(herdrStartRequest) bool { return false }
	setFindWindowsCodex(func(string) (windowsCodexInstallation, error) {
		return windowsCodexInstallation{}, errors.New("disabled during unit tests")
	})
	authFailDelay = 0
	pairFailDelay = 0
	// Release-build tests drive latestRel directly; never start the hourly poll.
	latestRel.once.Do(func() {})
	// The host's config roots (GitHub's Linux runners set XDG_CONFIG_HOME) must
	// not redirect tests that build their own home.
	for _, name := range []string{"XDG_CONFIG_HOME", "CURSOR_CONFIG_DIR", "CURSOR_DATA_DIR"} {
		os.Unsetenv(name)
	}
	// Tests expect the built-in agents to be installed; stand-ins make that hold
	// on any machine and keep the real ones out of reach.
	bins, err := os.MkdirTemp("", "calico-test-bin-")
	if err == nil {
		for _, name := range []string{"claude", "codex", "agy"} {
			err = errors.Join(err, os.WriteFile(filepath.Join(bins, name), []byte("#!/bin/sh\nexit 0\n"), 0o755))
		}
		err = errors.Join(err, os.Setenv("PATH", bins+string(os.PathListSeparator)+os.Getenv("PATH")))
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "stand-in agents: %v\n", err)
		os.Exit(1)
	}
	// Known up front: the background look would run in whichever test's home came
	// first, and outlive it.
	localAgentList.list, localAgentList.at = []string{"claude", "codex", "agy"}, time.Now().Add(24*time.Hour)
	code := m.Run()
	os.RemoveAll(bins)
	os.Exit(code)
}
