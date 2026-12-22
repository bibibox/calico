package web

import (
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
