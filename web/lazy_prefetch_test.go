package web

import (
	"encoding/json"
	"strings"
	"testing"
)

// The lazy files come into the browser's cache once, one after another, those after a failed one too; each is a file the Hub has.
func TestLazyFilesPrefetched(t *testing.T) {
	t.Parallel()
	assets, err := json.Marshal(Versions(FS).files)
	if err != nil {
		t.Fatal(err)
	}
	script := `
const assert = require("node:assert/strict");
globalThis.__calicoAssets = ` + string(assets) + `;
const asked = []; let busy = false, view = "", supported = false, slow;
// Advance the second hint's timer before it fires either event.
const setTimeout = (fn) => asked.length === 1 ? setImmediate(() => { busy = false; fn(); }) : null;
const clearTimeout = (id) => { if (id) clearImmediate(id); };
const assetUrl = (f) => f, document = {
  createElement(tag) {
    assert.equal(tag, "link");
    return { relList: { supports: (rel) => supported && rel === "prefetch" }, remove() { this.removed = true; busy = false; } };
  },
  head: { appendChild(link) {
    assert.equal(busy, false, "sequential requests");
    assert.equal(link.as, "script");
    assert.equal(link.rel, supported ? "prefetch" : "preload");
    assert.equal(link.fetchPriority, "low");
    asked.push(link.href);
    busy = true;
    if (asked.length === 2) slow = link;
    else setImmediate(() => { if (asked.length === 1) link.onerror(); else link.onload(); });
  } }
};
` + projJSCut(t, "20-input-menus-boot.js", "  var requestedScripts", "  // Before the user's own stylesheet") + `
(async () => {
  const connection = { saveData: true };
  Object.defineProperty(globalThis, "navigator", { value: { connection }, configurable: true });
  await prefetchLazyFiles();
  connection.saveData = false;
  connection.effectiveType = "2g";
  await prefetchLazyFiles();
  if (asked.length) throw Error("unexpected prefetch on metered or slow connection");
  connection.effectiveType = "4g";
  const files = Object.keys(__calicoAssets).filter(f => f.startsWith("app-")).sort();
  for (const [route, first] of [["", "panels"], ["pane", "viewer"], ["ext", "viewer"], ["projects", "projects"]]) {
    view = route; lazyFilesPrefetched = false; requestedScripts.clear(); asked.length = 0;
    await Promise.all([prefetchLazyFiles(), prefetchLazyFiles()]);
    assert.equal(asked[0], "app-" + first + ".js");
    assert.deepEqual(asked.slice().sort(), files);
    assert(!slow.removed, "do not cancel a slow preload");
    slow.onload();
    assert(slow.removed);
    supported = true;
  }
  process.stdout.write(asked.join(" "));
  lazyFilesPrefetched = false; asked.length = 0;
  await prefetchLazyFiles();
  assert.equal(asked.length, 0, "already requested scripts are skipped");
})();
`
	out, err := runNodeScript(t, "", script)
	files := strings.Fields(string(out))
	if err != nil || len(files) != 5 {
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
