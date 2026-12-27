package web

import (
	"strings"
	"testing"
)

// openEvents and sse-worker.js in node, tabs and streams faked: tabs share one stream, opened anew for each that joins
// and heard of by that one alone; a tab with the only copy vouches for its super_etag; an error reaches all, the next
// open too; the last tab to go closes it; a worker that can't load leaves each tab a stream of its own.
func TestTabsShareOneEventStream(t *testing.T) {
	t.Parallel()
	worker, err := rawFS.ReadFile("sse-worker.js")
	if err != nil {
		t.Fatal(err)
	}
	client := cutJS(t, "00-core-api-pickers.js", "  function openEvents(", "  // EventSource can't set headers")
	out, err := runNodeScriptOutput(t, "", `
const vm = require("node:vm"), assert = require("node:assert/strict");
const [worker, client] = process.argv.slice(1);
const streams = [];
class EventSource {
  constructor(url) { this.url = url; this.readyState = 0; this.on = {}; streams.push(this); }
  addEventListener(t, f) { this.on[t] = f; }
  close() { this.readyState = 2; }
  open() { this.readyState = 1; this.onopen({ type: "open" }); }
  fail(state) { this.readyState = state; this.onerror({ type: "error" }); }
  send(type, data, lastEventId = "") { this.on[type]?.({ type, data, lastEventId }); }
}
const live = () => streams.filter((s) => s.readyState !== 2);
const W = vm.createContext({ EventSource, setTimeout, clearTimeout });
vm.runInContext(worker, W);
function tab({ broken = false, fine = true, shared = true } = {}) {
  const page = { pagehide: new Set(), pageshow: new Set() };
  class SharedWorker {
    constructor() {
      const a = { postMessage: (m) => queueMicrotask(() => b.onmessage?.({ data: m })) }, b = { postMessage: (m) => queueMicrotask(() => a.onmessage?.({ data: m })), close() {} };
      this.port = a;
      if (broken) queueMicrotask(() => this.onerror()); else W.onconnect({ ports: [b] });
    }
  }
  const T = vm.createContext({ EventSource, encodeURIComponent, lazyAssetUrl: (f) => "/" + f, matchMedia: () => ({ matches: fine }),
    addEventListener: (t, f) => page[t].add(f), removeEventListener: (t, f) => page[t].delete(f), ...(shared ? { SharedWorker } : {}) });
  vm.runInContext(client + "\nthis.openEvents = openEvents;", T);
  return {
    join(tag) {
      const es = T.openEvents("/api/events?sessions=1", tag), log = [];
      es.onopen = () => log.push("open");
      es.onerror = () => log.push("error" + es.readyState);
      for (const t of ["super", "state", "state_delta"]) es.addEventListener(t, (e) => log.push(t + ":" + e.data + ":" + e.lastEventId));
      return { es, take: () => log.splice(0) };
    },
    leave: () => page.pagehide.forEach((f) => f()),
    back: () => page.pageshow.forEach((f) => f({ persisted: true })),
  };
}
const wait = () => new Promise((ok) => setTimeout(ok, 40));
(async () => {
  const t1 = tab(), a = t1.join("e1");
  await wait();
  assert.deepEqual(live().map((s) => s.url), ["/api/events?sessions=1&super_etag=e1"]);
  live()[0].open();
  live()[0].send("state", "whole", "v1");
  await wait();
  assert.deepEqual([a.take(), a.es.readyState], [["open", "state:whole:v1"], 1]);

  const t0 = tab();
  t0.join("e0");
  await 0; await 0;
  t0.leave(); // gone before it was let in
  await wait();
  assert.deepEqual(live().map((s) => s.url), ["/api/events?sessions=1"], "the first tab has moved on from the view it once vouched for");
  live()[0].open();
  await wait();
  a.take();

  const t2 = tab(), t3 = tab(), b = t2.join("e2"), c = t3.join("");
  await 0; await 0;
  live()[0].send("super", "slim", "e2b"); // before the new stream opens
  await wait();
  assert.deepEqual([a.take(), b.take(), c.take()], [["super:slim:e2b"], [], []], "a tab joining hears nothing of the stream before");
  assert.deepEqual(live().map((s) => s.url), ["/api/events?sessions=1"], "tabs restored together: one new stream, whole for all");
  live()[0].open();
  live()[0].send("super", "s", "e3");
  live()[0].send("state_delta", "d", "v2");
  await wait();
  const got = ["super:s:e3", "state_delta:d:v2"];
  assert.deepEqual([a.take(), b.take(), c.take()], [got, ["open", ...got], ["open", ...got]], "the first tab hears no open of others joining");

  live()[0].fail(0);
  live()[0].open();
  await wait();
  assert.deepEqual([a.take(), b.take(), c.take()], Array(3).fill(["error0", "open"]));
  live()[0].fail(2);
  await wait();
  assert.deepEqual([a.take(), a.es.readyState], [["error2"], 2]);

  a.es.close();
  const a2 = t1.join("");
  await wait();
  assert.equal(live().length, 1, "a tab opening it again brings it back for all");
  live()[0].open();
  await wait();
  assert.deepEqual([a2.take(), b.take(), c.take()], [["open"], ["error2", "open"], ["error2", "open"]]);
  assert.deepEqual(a.take(), [], "a closed one hears nothing");

  t2.leave(); // put away (bfcache), then brought back
  await wait();
  live()[0].send("state", "missed", "v3");
  await wait();
  assert.deepEqual(b.take(), []);
  t2.back();
  await wait();
  live()[0].open();
  live()[0].send("state", "whole", "v4");
  await wait();
  assert.deepEqual(b.take(), ["open", "state:whole:v4"], "a page brought back joins again");
  t1.leave(); t2.leave();
  await wait();
  assert.equal(live().length, 1);
  t3.leave();
  await wait();
  assert.equal(live().length, 0, "the last tab gone");

  for (const how of [{ broken: true }, { fine: false }, { shared: false }]) {
    const own = tab(how).join("e9");
    await wait();
    assert.deepEqual(live().map((s) => s.url), ["/api/events?sessions=1&super_etag=e9"], JSON.stringify(how));
    live()[0].open();
    live()[0].send("state", "x", "v");
    assert.deepEqual([own.take(), own.es.readyState], [["open", "state:x:v"], 1], JSON.stringify(how));
    live()[0].fail(2);
    assert.deepEqual([own.take(), own.es.readyState], [["error2"], 2], JSON.stringify(how));
    own.es.close();
  }
  console.log("ok");
  process.exit(0);
})().catch((e) => { console.log(e.stack); process.exit(1); });
`, string(worker), client)
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("shared events: %v\n%s", err, out)
	}
}
