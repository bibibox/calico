package calico

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The anonymous installer must verify the public release before it runs or
// replaces anything, and must never replace a development build.
func TestInstallScriptVerifiesReleaseBeforeReplacing(t *testing.T) {
	const base = "https://github.com/bibibox/calico/releases/download/v0.1.0/"
	src, err := os.ReadFile("../../docs/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	bin, www, ran := filepath.Join(root, "bin"), filepath.Join(root, "www"), filepath.Join(root, "new-ran")
	write := func(path, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := writeExecFile(path, []byte(data), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Fake curl serves only the two release URLs from www; anything else fails like curl -f.
	write(filepath.Join(bin, "curl"), fmt.Sprintf(`#!/bin/sh
while [ $# -gt 1 ]; do [ "$1" = -o ] && out=$2; shift; done
case "$1" in %[1]scalico-darwin-arm64|%[1]schecksums.txt) exec cp "%[2]s/${1##*/}" "$out" ;; esac
exit 22
`, base, www))
	write(filepath.Join(bin, "uname"), "#!/bin/sh\ncase \"$1\" in -m) echo arm64 ;; *) echo Darwin ;; esac\n")
	asset := "#!/bin/sh\ntouch '" + ran + "'\necho 'calico v0.1.0'\n"
	write(filepath.Join(www, "calico-darwin-arm64"), asset)
	sum := func(s string) string { return fmt.Sprintf("%x  calico-darwin-arm64\n", sha256.Sum256([]byte(s))) }
	release := "#!/bin/sh\necho 'calico v0.1.0'\n"
	dev := "#!/bin/sh\necho 'calico dev-abcdef0'\n"

	for _, tc := range []struct {
		name, old, sums string
		install         bool
	}{
		{"missing checksums", release, "", false},
		{"bad checksum", release, sum("tampered"), false},
		{"verified", "", sum(asset), true},
		{"dev build kept", dev, sum(asset), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			os.Remove(ran)
			os.Remove(filepath.Join(www, "checksums.txt"))
			if tc.sums != "" {
				write(filepath.Join(www, "checksums.txt"), tc.sums)
			}
			home := t.TempDir()
			target := filepath.Join(home, ".local", "bin", "calico")
			if tc.old != "" {
				write(target, tc.old)
			}
			cmd := exec.Command("sh", "-s")
			cmd.Stdin = bytes.NewReader(src)
			cmd.Env = []string{
				"PATH=" + bin + ":" + os.Getenv("PATH"),
				"HOME=" + home, "TMPDIR=" + t.TempDir(),
				"CALICO_NO_HERDR=1", "CALICO_NO_OPEN=1", "CALICO_VERSION=v0.1.0",
			}
			out, err := cmd.CombinedOutput()
			got, _ := os.ReadFile(target)
			_, ranErr := os.Stat(ran)
			want := tc.old
			if tc.install {
				want = asset
			}
			switch {
			case string(got) != want:
				t.Fatalf("calico = %q, want %q (err=%v):\n%s", got, want, err, out)
			case tc.install && err != nil:
				t.Fatalf("verified install failed: %v\n%s", err, out)
			case tc.old == release && (err == nil || ranErr == nil):
				t.Fatalf("unverified download must fail without running (err=%v, ran=%v):\n%s", err, ranErr == nil, out)
			}
		})
	}
}
