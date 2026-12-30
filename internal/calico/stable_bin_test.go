package calico

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestStableBin(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	if got := stableBin("/opt/calico", home); got != "/opt/calico" {
		t.Fatalf("an installed binary is used where it is, got %s", got)
	}
	dst := filepath.Join(home, "bin", "calico")
	for _, build := range []string{"first build", "second build"} {
		exe := filepath.Join(t.TempDir(), "go-build", "exe")
		if err := os.MkdirAll(filepath.Dir(exe), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := writeExecFile(exe, []byte(build), 0o755); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for range 8 { // starts at once, and again with the same build
			wg.Go(func() {
				if got := stableBin(exe, home); got != dst {
					t.Errorf("stableBin = %s, want %s", got, dst)
				}
			})
		}
		wg.Wait()
		for _, path := range []string{exe, dst} {
			if b, err := os.ReadFile(path); err != nil || string(b) != build {
				t.Fatalf("%s holds %q, %v; want %q", path, b, err, build)
			}
		}
		from, _ := os.Stat(exe)
		to, _ := os.Stat(dst)
		if !os.SameFile(from, to) {
			t.Fatal("calico is a copy: each hub a test starts would copy the whole test binary")
		}
	}
	if left, err := os.ReadDir(filepath.Dir(dst)); err != nil || len(left) != 1 {
		t.Fatalf("only calico stays in bin, got %v, %v", left, err)
	}
}
