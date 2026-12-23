package web

import "testing"

// A session's model, effort and permission mode, picked on its page: a restart is asked first, saying what it changes and
// which mode it keeps; a live one is told only what changed, and asked first when nothing would be asked any more.
func TestSwitchRun(t *testing.T) {
	t.Parallel()
	code := cutJS(t, "07g-project-launch.js", "  const NC_PERM = {", "  const projLaunchDlg") +
		cutJS(t, "07g-project-launch.js", "  const launchPermLabel", "\n\n") +
		"\n" + cutJS(t, "12-agent-view.js", "  const RUN_REST = [", "  // ───────────────────────────── one agent: streams")
	out, err := runNodeScript(t, "", `
const assert = require("node:assert/strict"), vm = require("node:vm");
const els = {}, el = (id) => (els[id] ||= { value: "", innerHTML: "", on: {}, addEventListener(t, f) { this.on[t] = f; } });
const c = { view: "pane", current: "w1:p1", SIDE_PAGE: false, pickOpen: null, location: { hash: "#/p/w1" }, said: [], sent: [], yes: true,
  $: el, actsOf: (v) => v?.actions || {}, find: () => c.v, normModelKind: (k) => k, modelInfoResolved: { "claude@": { default: "opus" }, "codex@": {} },
  resolveWorkerRunTuple: (v) => v.run, effectiveAgentStatus: (v) => v.status, copyLang: () => "zh", closePick() {}, syncPick() {}, toast() {}, noteLaunch() {}, paneCmd: () => ({ target: "T" }),
  launchEffortOptions: () => ({ effs: ["high"], html: "" }), launchModelOptions: () => "", friendlyModelDisplay: (m) => ({ name: m }), EFFORT_LABEL: {}, effortsFor: () => ["high"], esc: String,
  tx: (k, zh, vars) => zh.replace(/\{(\w+)\}/g, (_, n) => vars[n]), confirm: (m) => (c.said.push(m), c.yes),
  api: async (_, o) => { c.sent.push(o.body.input); }, launchEarly: async (b) => (c.sent.push(b), { pane_id: "w2:p1" }) };
vm.createContext(c);
vm.runInContext(process.argv[1], c);
const claude = (perm) => ({ kind: "claude", status: "idle", run: ["opus", "high"], perm, actions: { model: "reopen", permissions: ["plan", "default", "acceptEdits", "auto", "bypassPermissions"] } });
const codex = (perm) => ({ kind: "codex", status: "working", run: ["gpt", "high"], perm, actions: { model: "live", permissions: ["read-only", "auto", "full-access"] } });
async function pick(v, what) {
  Object.assign(c, { v, said: [], sent: [], view: "pane", current: "w1:p1" });
  vm.runInContext("syncRunPicks(find(), true)", c);
  Object.assign(el("#d-run-" + what[0]), { value: what[1] }).on.change();
  await new Promise((r) => setImmediate(r));
  return [c.said.join(), JSON.stringify(c.sent)];
}
(async () => {
  let [said, sent] = await pick(claude("auto"), ["perm", "plan"]);
  assert.match(said, /换成「计划模式」？[^]*重启[^]*模型保持「opus · 思考 · high」/);
  assert.doesNotMatch(said, /重新读|权限|风险/);
  assert.equal(sent, '[{"model":"opus","effort":"high","permission":"plan"}]');
  c.effortsFor = () => [];
  assert.equal((await pick(claude("auto"), ["perm", "plan"]))[1], sent, "its models not read yet: the effort stays");
  c.effortsFor = () => ["high"];
  [said, sent] = await pick(claude("auto"), ["model", "sonnet"]);
  assert.match(said, /换成「sonnet[^]*权限保持「自动」/);
  assert.equal(sent, '[{"model":"sonnet","effort":"high","permission":"auto"}]');
  [said, sent] = await pick(claude("dontAsk"), ["model", "sonnet"]);
  assert.match(el("#d-run-perm").innerHTML, /^<option value="dontAsk">不询问</, "a mode not on offer shows while it is in it");
  assert.match(said, /权限回到启动时的设置/);
  assert.equal(sent, '[{"model":"sonnet","effort":"high","permission":""}]');
  assert.match((await pick(claude("auto"), ["perm", "bypassPermissions"]))[0], /都不再问你/);

  assert.deepEqual(await pick(codex("auto"), ["perm", "read-only"]), ["", '[{"model":"","effort":"","permission":"read-only"}]']);
  assert.equal(c.v.perm, "read-only");
  c.yes = false;
  [said, sent] = await pick(codex("auto"), ["perm", "full-access"]);
  assert.match(said, /换成「完全访问」[^]*下一轮生效[^]*都不再问你/);
  assert.deepEqual([sent, el("#d-run-perm").value], ["[]", "auto"], "declined: nothing sent, the pick goes back");
})().catch((e) => { console.error(e); process.exit(1); });
`, code)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
