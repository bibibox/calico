package calico

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bibibox/calico/internal/nodetest"
)

// requireNode skips the test when node is not installed in PATH.
func requireNode(t testing.TB) {
	t.Helper()
	nodetest.LookPath(t)
}

// runTopicNodeScript supplies the current test executable to a Topics VM fixture.
func runTopicNodeScript(t testing.TB, dir, script string, args ...string) ([]byte, error) {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	guard, err := nodetest.GuardPath()
	if err != nil {
		t.Fatal(err)
	}
	nodeArgs := append([]string{"-e", script}, args...)
	return nodetest.Run(t, nodetest.Options{Dir: dir, Env: []string{
		"CALICO_TOPIC_TEST_BINARY=" + bin,
		"CALICO_TOPIC_TEST_HELPER=" + filepath.Join(filepath.Dir(guard), "topic-test-fixture.cjs"),
	}}, nodeArgs...)
}

// runNodeTest executes an inline JS test script under the shared Node test
// memory/timeout/process-group/anti-cycle cage with an optional working dir.
func runNodeTest(t testing.TB, dir, script string, args ...string) ([]byte, error) {
	t.Helper()
	return nodetest.RunScript(t, dir, script, args...)
}

// runNodeScript executes an inline JS test script in the current working dir
// under the shared Node test cage.
func runNodeScript(t testing.TB, script string, args ...string) ([]byte, error) {
	t.Helper()
	return nodetest.RunScript(t, "", script, args...)
}

// runNodeTestWithTimeout executes an inline JS test script with a custom timeout
// under the shared Node test cage.
func runNodeTestWithTimeout(t testing.TB, timeout time.Duration, dir, script string, args ...string) ([]byte, error) {
	t.Helper()
	nodeArgs := make([]string, 0, 2+len(args))
	nodeArgs = append(nodeArgs, "-e", script)
	nodeArgs = append(nodeArgs, args...)
	return nodetest.Run(t, nodetest.Options{Dir: dir, Timeout: timeout}, nodeArgs...)
}

// runNodeFile executes a JS script file under the shared Node test cage.
func runNodeFile(t testing.TB, dir, filePath string, args ...string) ([]byte, error) {
	t.Helper()
	return nodetest.RunFile(t, dir, filePath, args...)
}
