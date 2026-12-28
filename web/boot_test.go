package web

import (
	"strings"
	"testing"
)

// boot runs one at a time, and a page that throws before anything shows is never left blank: the offline card, then
// another try without the kept snapshot. One that throws under a sign-in or a page already up says so to its caller.
func TestBootNeverLeavesABlankPage(t *testing.T) {
	t.Parallel()
	src := projJSCut(t, "20-input-menus-boot.js", "  function boot() {", "  async function runBoot() {")
	script := `
const assert = require("node:assert/strict");
let bootInFlight = null, booted = false, offlineBootPending = false, login = false, runs = 0, run;
const log = [], app = { hidden: false }, $ = () => app, console = { error() {} };
const isLoginVisible = () => login, note = (n) => () => log.push(n);
const clearSnapCache = note("forget"), resetCachedHydration = note("reset"), showBootOfflineOverlay = note("card"), scheduleBootRetry = note("retry");
const runBoot = async () => { runs++; return run(); };
` + src + `
(async () => {
  let go; run = () => new Promise((r) => (go = r));
  const first = boot();
  assert.equal(boot(), first, "one at a time");
  go(); await first;
  assert.deepEqual([runs, bootInFlight, log], [1, null, []]);
  run = async () => { throw new Error("old snapshot"); };
  await boot();
  assert.deepEqual([log, app.hidden, offlineBootPending, bootInFlight], [["forget", "reset", "card", "retry"], true, true, null]);
  login = true; await assert.rejects(boot(), /old snapshot/);
  login = false; booted = true; await assert.rejects(boot(), /old snapshot/);
  assert.equal(log.length, 4);
  run = () => new Promise((r) => (go = r)); const old = boot();
  bootInFlight = null; run = async () => {}; const next = boot(); // signed in anew meanwhile
  go(); await old; assert.notEqual(next, old); await next;
  assert.equal(bootInFlight, null);
  process.stdout.write("ok");
})();
`
	if out, err := runNodeScriptOutput(t, "", script); err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("boot: %v\n%s", err, out)
	}
}
