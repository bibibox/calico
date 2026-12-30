package web

import (
	"os"
	"path/filepath"
	"testing"
)

// The topic last opened stays in the page's snapshot, however far down the list it is.
func TestRecentTopicInSnapshotCache(t *testing.T) {
	t.Parallel()
	cachePath, err := filepath.Abs("cache.js")
	if err != nil {
		t.Fatal(err)
	}
	cacheScript := `
const fs = require("node:fs");
const vm = require("node:vm");
const assert = require("node:assert/strict");

const cacheSrc = fs.readFileSync(process.argv[1], "utf8");
const lsMap = new Map([["calico.lastUnpinnedTopicRoot", "e99"]]);
const storage = {
  getItem: (k) => (lsMap.has(k) ? lsMap.get(k) : null),
  setItem: (k, v) => lsMap.set(k, String(v)),
  removeItem: (k) => lsMap.delete(k),
  get length() { return lsMap.size; },
  key: (i) => [...lsMap.keys()][i] ?? null,
};
const win = {
  location: { pathname: "/", origin: "http://127.0.0.1:7788" },
  navigator: {},
  document: { querySelector: () => null, getElementById: () => null, createElement: () => ({}) },
  localStorage: storage,
  sessionStorage: storage,
  setTimeout: () => 1, clearTimeout() {},
  Date, Map, Set, Array, Object, String, Number, Boolean, JSON, Math, RegExp, Promise, Error, Symbol, console,
};
win.window = win; win.self = win; win.globalThis = win;
const ctx = vm.createContext(win);
vm.runInContext(cacheSrc, ctx);

const topics = [];
for (let i = 1; i <= 35; i++) {
  topics.push({
    root_id: "e" + i,
    latest_id: "e" + i,
    total_count: 1,
    topic: "open-" + i,
    title: "Open " + i,
    pinned: i === 1,
    closed: false,
  });
}
topics.push({
  root_id: "e99",
  latest_id: "e104",
  total_count: 5,
  topic: "incident-tail",
  title: "Incident Tail",
  pinned: false,
  closed: false,
});
topics.push({
  root_id: "e99",
  latest_id: "e104",
  total_count: 5,
  topic: "incident-tail",
  title: "Incident Tail Dup",
  pinned: false,
  closed: false,
});

const compacted = win.__calicoCache.compactPayload(
  { router: { alive: true, status: "idle" }, entries: [], pending: [], pinned: [], workers: [], topics, pinned_topics: ["open-1"] },
  {},
  {}
);
const list = compacted?.sup?.topics || [];
assert.equal(list.length, 31, "first 30 topics + 1 deduplicated unpinned recent topic past index 30");
const tail = list.find((item) => item.root_id === "e99");
assert.ok(tail, "lastUnpinnedTopicRoot past index 30 must survive SWR compactPayload");
assert.equal(tail.topic, "incident-tail");
assert.equal(tail.pinned, false);
assert.equal(tail.closed, false);

// Full writeNow -> read roundtrip preserves the tail recent topic.
const wr = win.__calicoCache.writeNow(
  { sup: { router: { alive: true, status: "idle" }, entries: [], pending: [], pinned: [], workers: [], topics, pinned_topics: ["open-1"] }, state: { ok: true, agents: [], shells: [], machines: [] } },
  { origin: "http://127.0.0.1:7788", token: "t1", storage }
);
assert.equal(wr.ok, true);
const snap = win.__calicoCache.read({ origin: "http://127.0.0.1:7788", token: "t1", storage });
assert.ok(snap?.sup?.topics?.some((item) => item.root_id === "e99"), "SWR read snapshot must still contain lastUnpinnedTopicRoot");

// Throwing localStorage must degrade gracefully without throwing.
const badStorage = { getItem() { throw new Error("SecurityError"); } };
const safeCompacted = win.__calicoCache.compactPayload(
  { router: { alive: true, status: "idle" }, entries: [], pending: [], pinned: [], workers: [], topics },
  {},
  { storage: badStorage }
);
assert.equal((safeCompacted?.sup?.topics || []).length, 30, "throwing storage falls back cleanly to 30-topic cap");

// Topic-key preservation via calico.lastUnpinnedTopicMeta survives even when stored root_id differs from sup.topics root_id.
const metaMap = new Map([
  ["calico.lastUnpinnedTopicRoot", "e10"],
  ["calico.lastUnpinnedTopicMeta", JSON.stringify({ rootId: "e10", topic: "incident-tail", title: "Incident Tail" })],
]);
const metaStorage = {
  getItem: (k) => (metaMap.has(k) ? metaMap.get(k) : null),
  setItem: (k, v) => metaMap.set(k, String(v)),
  removeItem: (k) => metaMap.delete(k),
  get length() { return metaMap.size; },
  key: (i) => [...metaMap.keys()][i] ?? null,
};
const metaCompacted = win.__calicoCache.compactPayload(
  { router: { alive: true, status: "idle" }, entries: [], pending: [], pinned: [], workers: [], topics, pinned_topics: ["open-1"] },
  {},
  { storage: metaStorage }
);
assert.ok((metaCompacted?.sup?.topics || []).some((item) => item.root_id === "e99" && item.topic === "incident-tail"), "lastUnpinnedTopicMeta topic key preserves tail topic across root_id mismatch");
`
	if out, err := runNodeScript(t, "", cacheScript, cachePath); err != nil {
		t.Fatalf("recent topic in the snapshot cache: %v\n%s", err, out)
	}
}

// Tabs that do not all fit move along with a mouse wheel.
func TestTopicBarWheel(t *testing.T) {
	t.Parallel()
	appPath := filepath.Join(t.TempDir(), "app.js")
	if err := os.WriteFile(appPath, AppJS(), 0o600); err != nil {
		t.Fatal(err)
	}
	script := `
const assert = require("node:assert/strict");
const js = require("node:fs").readFileSync(process.argv[1], "utf8");
const wheelMatch = js.match(/tcTrackEl\?\.addEventListener\?\.\("wheel",\s*(\(e\)\s*=>\s*\{[\s\S]*?\}),\s*(\{\s*passive:\s*false\s*\})\)/);
assert.ok(wheelMatch, "missing { passive: false } wheel listener on tcTrackEl");
const wheelFnBody = wheelMatch[1];
const makeTrack = (scrollWidth, clientWidth, scrollLeft = 0) => ({ scrollWidth, clientWidth, scrollLeft });
const runWheel = (track, ev) => {
  const fn = new Function("tcTrackEl", "return (" + wheelFnBody + ");")(track);
  fn(ev);
};

// Case A: overflowing vertical wheel maps to scrollLeft and prevents default.
{
  const tr = makeTrack(600, 400, 10);
  let prevented = false;
  runWheel(tr, { deltaY: 45, deltaX: 0, preventDefault() { prevented = true; } });
  assert.equal(tr.scrollLeft, 55);
  assert.equal(prevented, true);
}
// Case B: non-overflowing track lets vertical wheel pass through untouched.
{
  const tr = makeTrack(400, 400, 0);
  let prevented = false;
  runWheel(tr, { deltaY: 60, deltaX: 0, preventDefault() { prevented = true; } });
  assert.equal(tr.scrollLeft, 0);
  assert.equal(prevented, false);
}
// Case C: horizontal wheel is not hijacked.
{
  const tr = makeTrack(600, 400, 20);
  let prevented = false;
  runWheel(tr, { deltaY: 5, deltaX: 30, preventDefault() { prevented = true; } });
  assert.equal(tr.scrollLeft, 20);
  assert.equal(prevented, false);
}
`
	if out, err := runNodeScript(t, "", script, appPath); err != nil {
		t.Fatalf("topic bar wheel: %v\n%s", err, out)
	}
}
