package calico

import (
	"path/filepath"
	"testing"
)

func TestCalicoImportedFiles(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "preview")
	s := &Server{home: home, dataDir: dir}
	for _, file := range []string{"uploads/day/a.png", "images/b.jpg", "router/memory/tasks/a.md", "router/scratch/data.yml"} {
		for _, base := range []string{".calico", legacyDirName} {
			p := filepath.Join(home, base, file)
			if got := s.importedFilePath(p); got != filepath.Join(dir, file) {
				t.Fatalf("%q mapped to %q", p, got)
			}
		}
	}
	for _, file := range []string{legacyDirName + "/token", legacyDirName + "/herd.db", legacyDirName + "/router/ROUTER.md", legacyDirName + "/uploads-other/a", "repo/images/b.jpg"} {
		p := filepath.Join(home, file)
		if got := s.importedFilePath(p); got != p {
			t.Fatalf("unexpected remap of %q", p)
		}
	}
}
