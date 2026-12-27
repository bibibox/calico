package web

import (
	"strings"
	"testing"
)

// A search in the sidebar covers the workers that ended longer ago than the Hub lists: they are asked for once, however
// often the list is drawn meanwhile, and again half a day later; a read that failed waits for a click; one a sign-out overtook changes nothing. They
// join searches only, each once, and never tell whose a session is.
func TestOlderWorkersJoinSearches(t *testing.T) {
	t.Parallel()
	src := projJSCut(t, "04-calico-chat.js", "  var _allKnownWorkersCache = null;", "  let _workerLookupCache =") +
		projJSCut(t, "11a-ext-history.js", "  // Workers ended longer ago", "  function collectSearchableTasks(") +
		projJSCut(t, "11a-ext-history.js", "  function parseCreatedMs(", "  function liveCreatedMs(")
	script := `
const assert = require("node:assert/strict");
let sup = {}, superSearchOpen = false, draws = 0, answer;
const asked = [], window = {};
const api = (path) => { asked.push(path); return new Promise((ok, no) => { answer = { ok, no }; }); };
const renderSessions = () => { draws++; };
` + src + `
const settle = () => new Promise((r) => setImmediate(r));
const names = () => searchableWorkers().map((w) => w.name + "@" + Date.parse(w.created_at) / 1000);
(async () => {
  const at = (s) => new Date(s * 1000).toISOString().replace(".000", ".123456");
  sup = { workers: [{ name: "live", created_at: at(900) }, { name: "a", ended: true, created_at: at(800) }], ended_worker_index: [{ name: "b", created_at: 700, ended_at: 750 }] };
  loadOlderWorkers();
  assert.deepEqual(asked, [], "nothing older: nothing asked");
  sup.ended_workers_truncated = true;
  loadOlderWorkers(); loadOlderWorkers();
  assert.deepEqual(asked, ["/api/super?workers=all"], "asked once");
  answer.no(new Error("down")); await settle();
  assert.equal(olderWorkers.failed && !olderWorkers.load && draws === 1, true, "a failure is shown");
  loadOlderWorkers();
  answer.ok({}); await settle();
  assert.equal(olderWorkers.failed && !olderWorkers.load, true, "an answer without them is a failure too");
  loadOlderWorkers();
  answer.ok({ workers: [
    { name: "live", created_at: at(900) }, { name: "a", ended: true, created_at: at(800) }, { name: "b", ended: true, created_at: at(700) },
    { name: "a", ended: true, created_at: at(100) }, { name: "old", ended: true, created_at: at(50) },
  ] }); await settle();
  assert.deepEqual(names(), ["live@900.123", "a@800.123", "b@700", "a@100.123", "old@50.123"], "each once; a name used again is another worker");
  assert.deepEqual(allKnownWorkers().map((w) => w.name), ["live", "a", "b"]);
  assert.equal(hasOlderWorkers(), false);
  loadOlderWorkers();
  assert.equal(asked.length, 3, "had: not asked again");
  olderWorkers.at -= 12 * 3600e3;
  loadOlderWorkers();
  assert.equal(asked.length, 4, "but in a page open for long: others have left the Hub's list since");
  assert.equal(names().length, 5, "what was had stays meanwhile");
  answer.ok({ workers: [{ name: "old", ended: true, created_at: at(50) }] }); await settle();
  resetOlderWorkers();
  loadOlderWorkers();
  const late = answer, drawn = draws;
  resetOlderWorkers();
  late.ok({ workers: [{ name: "old", ended: true, created_at: at(50) }] }); await settle();
  assert.equal(draws, drawn);
  assert.deepEqual(names(), ["live@900.123", "a@800.123", "b@700"], "signed out meanwhile");
  process.stdout.write("ok");
})();
`
	if out, err := runNodeScript(t, "", script); err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("older workers: %v\n%s", err, out)
	}
}
