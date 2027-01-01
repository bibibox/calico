package web

import (
	"bytes"
	"strings"
	"testing"
	"testing/fstest"
)

func TestServedScriptsAreMinified(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"app.js", "app-panels.js", "app-worker.js", "app-viewer.js", "app-projects.js", "app-today.js", "i18n.js", "i18n-en.js",
		"cache.js", "quota.js", "share-card.js", "sse-worker.js"} {
		src, err := FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, problem := minifyJS(src); problem != "" {
			t.Errorf("%s would be served as it is: %s", name, problem)
		}
		out, err := ReadServed(FS, name)
		if err != nil || len(out) == 0 || len(out) >= len(src) {
			t.Errorf("%s: %d bytes of %d (%v)", name, len(out), len(src), err)
		}
	}
	// What one file has for another goes by names that stay.
	for name, want := range map[string]string{"app-panels.js": "window.__calicoRegisterPanels=", "i18n.js": "CalicoI18n", "app.js": "__calicoRegisterPanels"} {
		if out, _ := ReadServed(FS, name); !strings.Contains(string(out), want) {
			t.Errorf("%s has lost %s", name, want)
		}
	}
}

func TestReadServedLeavesTheRestAlone(t *testing.T) {
	t.Parallel()
	fsys := fstest.MapFS{
		"broken.js":     {Data: []byte("let a = ;  // not a script")},
		"vendor/lib.js": {Data: []byte("var  lib = 1;")},
		"app.css":       {Data: []byte("a { color: red }")},
	}
	for name, f := range fsys {
		if out, err := ReadServed(fsys, name); err != nil || !bytes.Equal(out, f.Data) {
			t.Errorf("%s = %q, %v", name, out, err)
		}
	}
	if _, err := ReadServed(fsys, "none.js"); err == nil {
		t.Error("a file that is not there gave no error")
	}
}
