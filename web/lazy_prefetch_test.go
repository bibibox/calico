package web

import (
	"strings"
	"testing"
)

// The lazy files come into the browser's cache once, one after another, those after a failed one too; each is a file the Hub has.
func TestLazyFilesPrefetched(t *testing.T) {
	t.Parallel()
	script := `
const asked = []; let busy = 0;
const assetUrl = (f) => f, fetch = async (f) => {
  asked.push(f);
  if (busy++) throw process.exit(1);
  await new Promise((r) => setTimeout(r, 2));
  if (asked.length === 1) { busy--; throw new Error("down"); }
  return { blob: async () => { busy--; } };
};
` + projJSCut(t, "20-input-menus-boot.js", "  var lazyFilesPrefetched", "  // Before the user's own stylesheet") + `
(async () => {
  const connection = { saveData: true };
  Object.defineProperty(globalThis, "navigator", { value: { connection }, configurable: true });
  await prefetchLazyFiles();
  connection.saveData = false;
  connection.effectiveType = "2g";
  await prefetchLazyFiles();
  if (asked.length) throw Error("unexpected prefetch on metered or slow connection");
  connection.effectiveType = "4g";
  await Promise.all([prefetchLazyFiles(), prefetchLazyFiles()]);
  process.stdout.write(asked.join(" "));
})();
`
	out, err := runNodeScript(t, "", script)
	files := strings.Fields(string(out))
	if err != nil || len(files) < 3 {
		t.Fatalf("prefetch: %v %q", err, out)
	}
	seen := map[string]bool{}
	for _, name := range files {
		if _, err := FS.ReadFile(name); err != nil || seen[name] {
			t.Errorf("%s: %v, asked before: %v", name, err, seen[name])
		}
		seen[name] = true
	}
}
