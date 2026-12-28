// Package nodetest provides a hardened runner for Node.js frontend unit tests.
// Every spawned node process receives a strict V8 old-space memory cap, a
// bounded execution timeout with Unix process-group kill (leaving zero orphan
// processes), and a preloaded safety guard (--require scripts/node-test-guard.cjs)
// that prevents circular fake-DOM AssertionError/util.inspect memory blowups.
package nodetest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	// DefaultMaxOldSpaceMB caps V8 old-space heap size for Node test processes.
	// Plenty for every frontend VM test while preventing multi-GiB runaway OOM.
	DefaultMaxOldSpaceMB = 1024

	// DefaultTimeout bounds any single Node test invocation; the longest take 10 s alone, and minutes on a busy CI Mac.
	DefaultTimeout = 3 * time.Minute

	// DefaultWaitDelay bounds I/O drain after a timed-out process group is killed.
	DefaultWaitDelay = 3 * time.Second

	// maxArgLen is Linux's limit on one argument (MAX_ARG_STRLEN). A longer
	// `-e` script is read from a file by evalFile, which drops the file's path
	// from process.argv so the script sees the same arguments.
	maxArgLen = 128 << 10
	evalFile  = `require("vm").runInThisContext(require("fs").readFileSync(process.argv.splice(1, 1)[0], "utf8"), { filename: "[eval]" })`
)

// Options customizes a single caged Node invocation.
type Options struct {
	// Dir sets cmd.Dir when non-empty.
	Dir string
	// Timeout overrides DefaultTimeout when > 0.
	Timeout time.Duration
	// MaxOldSpaceMB overrides DefaultMaxOldSpaceMB when > 0.
	MaxOldSpaceMB int
	// Env appends extra KEY=VALUE pairs on top of os.Environ().
	Env []string
	// StdoutOnly captures stdout via cmd.Output instead of cmd.CombinedOutput.
	StdoutOnly bool
	// SkipGuard disables --require scripts/node-test-guard.cjs (for meta-tests only).
	SkipGuard bool
}

// LookPath locates the node executable or skips the test when unavailable.
func LookPath(t testing.TB) string {
	t.Helper()
	bin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	return bin
}

// GuardPath returns the absolute path to scripts/node-test-guard.cjs.
func GuardPath() (string, error) {
	if _, file, _, ok := runtime.Caller(0); ok && file != "" {
		candidate := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "scripts", "node-test-guard.cjs"))
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			return candidate, nil
		}
	}
	wd, err := os.Getwd()
	if err == nil {
		dir := wd
		for i := 0; i < 6; i++ {
			candidate := filepath.Join(dir, "scripts", "node-test-guard.cjs")
			if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
				return candidate, nil
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	return "", fmt.Errorf("scripts/node-test-guard.cjs not found")
}

// WithNodeMemoryLimitEnv returns an environment slice with NODE_OPTIONS
// containing --max-old-space-size=<maxOldSpaceMB> appended last so it takes
// precedence over any pre-existing setting without discarding unrelated flags.
func WithNodeMemoryLimitEnv(baseEnv []string, maxOldSpaceMB int) []string {
	if maxOldSpaceMB <= 0 {
		maxOldSpaceMB = DefaultMaxOldSpaceMB
	}
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	flag := "--max-old-space-size=" + strconv.Itoa(maxOldSpaceMB)
	out := make([]string, 0, len(baseEnv)+1)
	var existing string
	for _, kv := range baseEnv {
		if strings.HasPrefix(kv, "NODE_OPTIONS=") {
			v := strings.TrimSpace(strings.TrimPrefix(kv, "NODE_OPTIONS="))
			if v != "" {
				if existing != "" {
					existing += " "
				}
				existing += v
			}
			continue
		}
		out = append(out, kv)
	}
	if existing != "" {
		out = append(out, "NODE_OPTIONS="+existing+" "+flag)
	} else {
		out = append(out, "NODE_OPTIONS="+flag)
	}
	return out
}

// middayZone is a time zone where it is about noon now: a script's "20 minutes
// ago" is then always today, never split off by a day divider past midnight.
func middayZone(now time.Time) string {
	return fmt.Sprintf("Etc/GMT%+d", now.UTC().Hour()-12) // POSIX sign: +N is N hours behind UTC
}

// Run executes node under the memory/timeout/process-group/guard cage.
func Run(t testing.TB, opts Options, nodeArgs ...string) ([]byte, error) {
	t.Helper()
	nodeBin := LookPath(t)

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	maxMB := opts.MaxOldSpaceMB
	if maxMB <= 0 {
		maxMB = DefaultMaxOldSpaceMB
	}

	fullArgs := make([]string, 0, len(nodeArgs)+2)
	if !opts.SkipGuard {
		guardPath, err := GuardPath()
		if err != nil {
			t.Fatalf("nodetest: %v", err)
		}
		fullArgs = append(fullArgs, "--require", guardPath)
	}
	if len(nodeArgs) > 1 && nodeArgs[0] == "-e" && len(nodeArgs[1]) >= maxArgLen {
		file := filepath.Join(t.TempDir(), "script.js")
		if err := os.WriteFile(file, []byte(nodeArgs[1]), 0o600); err != nil {
			t.Fatalf("nodetest: %v", err)
		}
		nodeArgs = append([]string{"-e", evalFile, file}, nodeArgs[2:]...)
	}
	fullArgs = append(fullArgs, nodeArgs...)

	parent := t.Context()
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, nodeBin, fullArgs...)
	if opts.Dir != "" {
		cmd.Dir = opts.Dir
	}
	baseEnv := append(os.Environ(), "TZ="+middayZone(time.Now()))
	if len(opts.Env) > 0 {
		baseEnv = append(baseEnv, opts.Env...)
	}
	cmd.Env = WithNodeMemoryLimitEnv(baseEnv, maxMB)
	pg := configureProcGroup(cmd)

	var (
		outBuf bytes.Buffer
		errBuf bytes.Buffer
	)
	cmd.Stdout = &outBuf
	if opts.StdoutOnly {
		cmd.Stderr = &errBuf
	} else {
		cmd.Stderr = &outBuf
	}

	if err := cmd.Start(); err != nil {
		return nil, err
	}
	err := pg.waitAndKill(cmd)
	out := outBuf.Bytes()
	if opts.StdoutOnly && err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && len(exitErr.Stderr) == 0 && errBuf.Len() > 0 {
			exitErr.Stderr = errBuf.Bytes()
		}
	}
	if err != nil && ctx.Err() == context.DeadlineExceeded {
		return out, fmt.Errorf("node test timed out after %s: %w", timeout, err)
	}
	return out, err
}

// RunScript runs `node -e <script> [args...]` inside the test cage.
func RunScript(t testing.TB, dir, script string, args ...string) ([]byte, error) {
	t.Helper()
	nodeArgs := make([]string, 0, 2+len(args))
	nodeArgs = append(nodeArgs, "-e", script)
	nodeArgs = append(nodeArgs, args...)
	return Run(t, Options{Dir: dir}, nodeArgs...)
}

// RunScriptOutput runs `node -e <script> [args...]` and returns stdout only.
func RunScriptOutput(t testing.TB, dir, script string, args ...string) ([]byte, error) {
	t.Helper()
	nodeArgs := make([]string, 0, 2+len(args))
	nodeArgs = append(nodeArgs, "-e", script)
	nodeArgs = append(nodeArgs, args...)
	return Run(t, Options{Dir: dir, StdoutOnly: true}, nodeArgs...)
}

// RunFile runs `node <filePath> [args...]` inside the test cage.
func RunFile(t testing.TB, dir, filePath string, args ...string) ([]byte, error) {
	t.Helper()
	nodeArgs := make([]string, 0, 1+len(args))
	nodeArgs = append(nodeArgs, filePath)
	nodeArgs = append(nodeArgs, args...)
	return Run(t, Options{Dir: dir}, nodeArgs...)
}

// CheckSyntax runs `node --check <filePath>` inside the test cage.
func CheckSyntax(t testing.TB, dir, filePath string) ([]byte, error) {
	t.Helper()
	return Run(t, Options{Dir: dir}, "--check", filePath)
}
