package nodetest

import (
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestWithNodeMemoryLimitEnv(t *testing.T) {
	t.Parallel()

	t.Run("injects_default_when_unset", func(t *testing.T) {
		got := WithNodeMemoryLimitEnv([]string{"PATH=/usr/bin"}, 0)
		found := ""
		for _, kv := range got {
			if strings.HasPrefix(kv, "NODE_OPTIONS=") {
				found = kv
			}
		}
		want := "NODE_OPTIONS=--max-old-space-size=1024"
		if found != want {
			t.Fatalf("NODE_OPTIONS = %q, want %q", found, want)
		}
	})

	t.Run("preserves_unrelated_flags_and_appends_cap_last", func(t *testing.T) {
		base := []string{"FOO=bar", "NODE_OPTIONS=--trace-warnings --max-old-space-size=8192"}
		got := WithNodeMemoryLimitEnv(base, 512)
		var nodeOpts []string
		for _, kv := range got {
			if strings.HasPrefix(kv, "NODE_OPTIONS=") {
				nodeOpts = append(nodeOpts, kv)
			}
		}
		if len(nodeOpts) != 1 {
			t.Fatalf("expected 1 NODE_OPTIONS entry, got %v", nodeOpts)
		}
		want := "NODE_OPTIONS=--trace-warnings --max-old-space-size=8192 --max-old-space-size=512"
		if nodeOpts[0] != want {
			t.Fatalf("NODE_OPTIONS = %q, want %q", nodeOpts[0], want)
		}
	})
}

func TestRunAppliesHeapLimitAndGuard(t *testing.T) {
	t.Parallel()
	LookPath(t)

	script := `
const v8 = require("v8");
const util = require("util");
const limitMB = Math.round(v8.getHeapStatistics().heap_size_limit / (1024 * 1024));
const opts = util.inspect.defaultOptions;
console.log(JSON.stringify({
  guard: Boolean(globalThis[Symbol.for("calico.nodeTestGuardInstalled")]),
  limitMB,
  depth: opts.depth,
  maxArrayLength: opts.maxArrayLength,
  maxStringLength: opts.maxStringLength,
  breakLength: opts.breakLength,
  getters: opts.getters,
}));
`
	out, err := Run(t, Options{MaxOldSpaceMB: 256, Timeout: 15 * time.Second}, "-e", script)
	if err != nil {
		t.Fatalf("Run failed: %v\n%s", err, string(out))
	}
	s := strings.TrimSpace(string(out))
	if !strings.Contains(s, `"guard":true`) {
		t.Fatalf("expected preload guard installed, got: %s", s)
	}
	if !strings.Contains(s, `"depth":3`) || !strings.Contains(s, `"maxArrayLength":20`) || !strings.Contains(s, `"maxStringLength":500`) || !strings.Contains(s, `"getters":false`) {
		t.Fatalf("unexpected util.inspect.defaultOptions: %s", s)
	}
	// Verify V8 heap_size_limit reflects --max-old-space-size=256 (V8 adds small young-gen overhead).
	idx := strings.Index(s, `"limitMB":`)
	if idx < 0 {
		t.Fatalf("missing limitMB in %s", s)
	}
	rest := s[idx+len(`"limitMB":`):]
	if comma := strings.IndexByte(rest, ','); comma >= 0 {
		rest = rest[:comma]
	}
	limitMB, err := strconv.Atoi(strings.TrimSpace(rest))
	if err != nil {
		t.Fatalf("parse limitMB %q: %v", rest, err)
	}
	if limitMB <= 0 || limitMB > 512 {
		t.Fatalf("expected heap_size_limit bounded near 256 MiB, got %d MiB", limitMB)
	}
}

func TestRunScriptPastArgLimit(t *testing.T) {
	t.Parallel()
	script := "/*" + strings.Repeat("x", maxArgLen) + "*/ const fs = require('fs'); console.log(process.argv.slice(1).join(), typeof fs.readFileSync)"
	out, err := RunScript(t, "", script, "a", "b")
	if err != nil || strings.TrimSpace(string(out)) != "a,b function" {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestMiddayZone(t *testing.T) {
	t.Parallel()
	for h := range 24 {
		now := time.Date(2026, 12, 23, h, 30, 0, 0, time.UTC)
		loc, err := time.LoadLocation(middayZone(now))
		if err != nil || now.In(loc).Hour() != 12 {
			t.Fatalf("%02d:30 UTC in %s: %v, %v", h, middayZone(now), now.In(loc), err)
		}
	}
}

func TestGuardWallClockTimeoutExits124(t *testing.T) {
	t.Parallel()
	LookPath(t)

	start := time.Now()
	out, err := Run(
		t,
		Options{
			Timeout: 10 * time.Second,
			Env:     []string{"CALICO_NODE_TEST_TIMEOUT_MS=200"},
		},
		"-e",
		`setTimeout(() => {}, 60000);`,
	)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected exit 124 from guard timeout, got nil (output: %s)", string(out))
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 124 {
		t.Fatalf("expected ExitError code 124, got %v (output: %s)", err, string(out))
	}
	if !strings.Contains(string(out), "wall-clock timeout exceeded (200ms)") {
		t.Fatalf("expected timeout diagnostic in output, got: %s", string(out))
	}
	if elapsed > 5*time.Second {
		t.Fatalf("guard timeout took too long: %v", elapsed)
	}
}

func TestGuardSyncInfiniteLoopKilledByWatchdog(t *testing.T) {
	t.Parallel()
	LookPath(t)

	start := time.Now()
	out, err := Run(
		t,
		Options{
			Timeout: 10 * time.Second,
			Env:     []string{"CALICO_NODE_TEST_TIMEOUT_MS=200"},
		},
		"-e",
		`while (true) {}`,
	)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected watchdog termination for sync infinite loop, got nil (output: %s)", string(out))
	}
	if !strings.Contains(string(out), "watchdog killing pid") {
		t.Fatalf("expected watchdog diagnostic in output, got: %s", string(out))
	}
	if elapsed > 5*time.Second {
		t.Fatalf("watchdog took too long to kill sync infinite loop: %v", elapsed)
	}
}

func TestGuardTimeoutBoundaryValues(t *testing.T) {
	t.Parallel()
	LookPath(t)

	for _, raw := range []string{"0", "-5", "0.5", "9999999999"} {
		t.Run("timeout_"+raw, func(t *testing.T) {
			out, err := Run(
				t,
				Options{
					Timeout: 10 * time.Second,
					Env:     []string{"CALICO_NODE_TEST_TIMEOUT_MS=" + raw},
				},
				"-e",
				`setTimeout(() => console.log("ok"), 40);`,
			)
			if err != nil {
				t.Fatalf("expected boundary timeout %q not to trigger immediate kill, got err=%v out=%s", raw, err, string(out))
			}
			if !strings.Contains(string(out), "ok") {
				t.Fatalf("expected output ok for timeout %q, got %s", raw, string(out))
			}
		})
	}
}
