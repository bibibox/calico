package calico

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

// os/exec copies git's stdout from a pipe whose WriteTo falls back to io.Copy,
// which prefers the destination's ReadFrom: the bound must hold anyway.
func TestProjectGitOutputBoundedThroughCopy(t *testing.T) {
	src := struct{ io.Reader }{bytes.NewReader(make([]byte, projectGitOutputMax+1))}
	if n, err := io.Copy(&projectGitBuffer{}, src); err == nil || n > projectGitOutputMax {
		t.Fatalf("copied %d bytes, err %v; want an error within %d bytes", n, err, projectGitOutputMax)
	}
}

func TestLocalProjectGitPlainFolder(t *testing.T) {
	s := newTestAPIHub(t, "hub").srv
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path, _ := s.projectDirNamer()(dir)
	if res, err := s.localProjectGit(context.Background(), path, ""); err != nil || len(res.Commits) != 0 {
		t.Fatalf("plain folder timeline = %+v, %v; want empty", res, err)
	}
	if res, err := s.localProjectGit(context.Background(), path, strings.Repeat("a", 40)); err == nil {
		t.Fatalf("plain folder commit detail = %+v, want an error", res)
	}
}
