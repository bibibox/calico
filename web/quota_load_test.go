package web

import (
	"os"
	"strings"
	"testing"
)

// quota.js and quota.css come once the page is up (20's startQuota), or as the popover is first asked for: once each,
// the stylesheet first and before the user's own, the latest event pushed meanwhile not lost, a failed load tried again.
func TestQuotaLoadsAfterThePage(t *testing.T) {
	t.Parallel()
	index, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(index), "/quota.") {
		t.Fatal("index.html loads quota files before the first paint")
	}
	src := projJSCut(t, "20-input-menus-boot.js", "  var quotaLoad = null;", "  var shareCardLoadPromise = null;") +
		projJSCut(t, "20-input-menus-boot.js", "  // A lazy file didn't come:", "  function ensureAppPanelsLoaded(")
	script := `
const assert = require("node:assert/strict");
const added = [], idle = [], log = [], toasts = [];
let fail = "", custom = null;
const head = { children: [], appendChild(n) { this.children.push(n); land(n); }, insertBefore(n, at) { this.children.splice(this.children.indexOf(at), 0, n); land(n); } };
function land(n) {
  const url = n.href || n.src; added.push(url);
  setImmediate(() => {
    if (fail && url.includes(fail)) return n.on.error?.();
    if (url.includes("quota.js")) window.__calicoQuota = { init: () => log.push("init"), onEvent: (e) => log.push("event " + e.n), open: () => log.push("open") };
    n.on.load?.();
  });
}
const document = { head, createElement: () => ({ on: {}, addEventListener(t, f) { this.on[t] = f; }, remove() { head.children.splice(head.children.indexOf(this), 1); } }), querySelector: () => custom, getElementById: () => updated };
let updated = null, liveEv = { readyState: 0 }, sseEverOpened = true;
const esOpenState = () => 1;
const window = {}, requestIdleCallback = (f) => idle.push(f), tx = (k, zh) => zh, toast = (m) => toasts.push(m), assetUrl = (f) => "/" + f + "?v=1";
const hubLostError = () => Object.assign(new Error("hub lost"), { hubLost: true });
const api = null, resolveActiveQuotaContext = null, resolveDispatchQuotaContext = null;
` + src + `
const settle = async () => { for (let i = 0; i < 20; i++) await new Promise((r) => setImmediate(r)); };
(async () => {
  custom = { parentNode: head }; head.children.push(custom);
  startQuota();
  assert.deepEqual(added, [], "nothing before the page is idle");
  onQuotaEvent({ n: 1 }); onQuotaEvent({ n: 2 });
  fail = "quota.js";
  idle.splice(0).forEach((f) => f());
  await settle();
  assert.deepEqual(added, ["/quota.css?v=1", "/quota.js?v=1"], "one load for all who asked");
  assert.deepEqual([log, toasts], [[], []], "a load nobody asked for fails quietly");
  openQuota(); await settle();
  liveEv.readyState = 1;
  openQuota(); await settle();
  updated = {};
  openQuota(); await settle();
  assert.deepEqual(toasts, ["hub lost", "订阅额度面板加载失败，请重试", "Calico 已更新，刷新页面后再打开"], "one asked for says why: the Hub away, the file, the page out of date");
  fail = ""; added.length = 0; idle.length = 0;
  onQuotaEvent({ n: 3 });
  assert.equal(idle.length, 1, "the next event tries again");
  idle.splice(0).forEach((f) => f());
  openQuota(); await settle();
  assert.deepEqual(added, ["/quota.css?v=1", "/quota.js?v=1"]);
  assert.deepEqual(log, ["init", "event 3", "open"], "started, then the latest event, then opened");
  assert.equal(head.children.indexOf(custom), head.children.filter((n) => n.href).length, "the user's stylesheet stays last");
  onQuotaEvent({ n: 4 }); startQuota(); openQuota(); await settle();
  assert.deepEqual(log.slice(3), ["event 4", "init", "open"], "loaded: straight through, begun anew on a sign-in");
  assert.equal(added.length, 2, "loaded once");
  process.stdout.write("ok");
})();
`
	if out, err := runNodeScriptOutput(t, "", script); err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("quota load: %v\n%s", err, out)
	}
}
