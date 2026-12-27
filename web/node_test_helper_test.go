package web

import (
	"path/filepath"
	"testing"

	"github.com/bibibox/calico/internal/nodetest"
)

func runNodeCheck(t testing.TB, dir, filePath string) ([]byte, error) {
	t.Helper()
	return nodetest.CheckSyntax(t, dir, filePath)
}

func runNodeScript(t testing.TB, dir, script string, args ...string) ([]byte, error) {
	t.Helper()
	return nodetest.RunScript(t, dir, script, args...)
}

func runNodeScriptOutput(t testing.TB, dir, script string, args ...string) ([]byte, error) {
	t.Helper()
	return nodetest.RunScriptOutput(t, dir, script, args...)
}

// inlinedAppJS is app.js with the worker drawer and file viewer in place of their stubs (scripts/web-bundle.cjs).
func inlinedAppJS(t testing.TB) []byte {
	t.Helper()
	out, err := runNodeScriptOutput(t, "", `process.stdout.write(require(process.argv[1]).readWebInlinedAppJS(".."))`, filepath.Join("..", "scripts", "web-bundle.cjs"))
	if err != nil {
		t.Fatalf("inlined app.js: %v", err)
	}
	return out
}
