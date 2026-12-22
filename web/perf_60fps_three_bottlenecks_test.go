package web

import (
	"strings"
	"testing"
)

func TestPerf60FpsThreeBottlenecksContracts(t *testing.T) {
	t.Parallel()

	readAsset := func(name string) string {
		t.Helper()
		b, err := FS.ReadFile(name)
		if err != nil {
			t.Fatalf("FS.ReadFile(%s): %v", name, err)
		}
		return string(b)
	}
	js := readAsset("app.js")
	panels := readAsset("app-panels.js")
	cacheJS := readAsset("cache.js")

	// 1. Bottleneck 1: chunked loadOlder with contiguity guard and scroll read-before-write
	//    (without content-visibility: auto on #super-thread rows, and with assistant auto-fold
	//    removed so main-timeline renders perform zero Calico-reply height measurement).
	for _, needle := range []string{
		"olderChunkBeforeId",
		"curSH",
	} {
		if !strings.Contains(js, needle) {
			t.Fatalf("app.js missing Bottleneck 1 optimization contract: %q", needle)
		}
	}
	if strings.Contains(js, "syncCalicoHistoryFolds") {
		t.Fatal("app.js must not reintroduce syncCalicoHistoryFolds layout-measure pass")
	}

	// 2. Bottleneck 2: 2-frame lazy drawer open decoupling (Calico has no Peer modal to patch).
	if !strings.Contains(js, "function yieldLazyOpenFrame()") {
		t.Fatal("app.js must define yieldLazyOpenFrame() to decouple lazy script execution from modal/drawer open")
	}
	if strings.Contains(panels, "syncPeerTabBadges") {
		t.Fatal("app-panels.js must not bring back the removed Peer modal")
	}

	// 3. Bottleneck 3: cached reload CLS elimination (cacheTailFloorId deferral, recentListH reservation, file_meta preservation).
	for _, needle := range []string{
		"cacheTailFloorId",
		"cacheDeferredOlder",
		`store.get("recentListH"`,
		`store.set("recentListH"`,
	} {
		if !strings.Contains(js, needle) {
			t.Fatalf("app.js missing Bottleneck 3 CLS contract: %q", needle)
		}
	}
	if !strings.Contains(cacheJS, "file_meta") {
		t.Fatal("cache.js must preserve compact file_meta {path, w, h} entries for zero-CLS image instant paint")
	}

	// Runtime verification of cache.js compactEntry file_meta preservation inside the hard-caged Node runner.
	script := `
const assert = require("assert");
const vm = require("vm");
const fs = require("fs");
const storage = new Map();
const ctx = {
  window: {},
  console,
  TextEncoder,
  Uint32Array,
  Date,
  Math,
  JSON,
  Set,
  Map,
  Array,
  Object,
  String,
  Number,
  Boolean,
  setTimeout,
  clearTimeout,
  location: { origin: "http://127.0.0.1:18788" },
  localStorage: {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
    key: (i) => Array.from(storage.keys())[i] ?? null,
    get length() { return storage.size; },
  },
};
ctx.window = ctx;
ctx.globalThis = ctx;
vm.createContext(ctx);
vm.runInContext(fs.readFileSync("cache.js", "utf8"), ctx);
const api = ctx.window.__calicoCache;
assert.ok(api, "__calicoCache registered");
const res = api.writeNow({
  sup: {
    chat_revision: 7,
    entries: [{
      id: "e1",
      role: "user",
      at: 1700000000,
      text: "img",
      files: ["a.png"],
      file_meta: [
        { path: "a.png", w: 1200, h: 800, extra: "drop" },
        { path: "bad.png", w: 0, h: 100 },
      ],
    }],
  },
  state: { ok: true, agents: [], shells: [] },
}, { origin: "http://127.0.0.1:18788", token: "test-tok", storage: ctx.localStorage });
assert.strictEqual(res && res.ok, true, "cache writeNow should succeed");
const snap = api.read({ origin: "http://127.0.0.1:18788", token: "test-tok", storage: ctx.localStorage });
assert.ok(snap && snap.sup && snap.sup.entries.length === 1);
assert.deepStrictEqual(snap.sup.entries[0].file_meta, [{ path: "a.png", w: 1200, h: 800 }]);
`
	if out, err := runNodeScriptOutput(t, "", script); err != nil {
		t.Fatalf("node cache.js file_meta check failed: %v\n%s", err, string(out))
	}
}
