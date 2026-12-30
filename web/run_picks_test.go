package web

import "testing"

// Names and efforts as they are given (00, 06, 20): a catalog's name to the letter, one without a name by its ID, less the
// Magpie Calico keeps on it, whatever another agent calls that ID; an effort by its own word, in every language.
func TestNamesAsGiven(t *testing.T) {
	t.Parallel()
	code := cutJS(t, "00-core-api-pickers.js", "  function catalogModelLabelOf(", "  function resolveWorkerRunTuple(") +
		cutJS(t, "06-calico-asks-compose.js", "  function effortsFor(", "  function formatRunModelDisplay(") +
		cutJS(t, "20-input-menus-boot.js", "  function launchModelChoices(", "  // Whether built-in agent k (canonical")
	out, err := runNodeScript(t, "", `
const assert = require("node:assert/strict"), vm = require("node:vm");
const c = { esc: String, tx: (k, zh, vars) => zh.replace(/\{(\w+)\}/g, (_, n) => vars[n]), agyRejectsEffort: () => false, PI_THINKING_SUFFIX_RE: /$^/, pluginById: new Map(),
  modelInfoResolved: { "codex@": { models: [{ id: "gpt-5.5", label: "GPT-5.5" }] }, "claude-box-0123456789@": { models: [{ id: "relay/ark/seed@box-0123456789", label: "seed (ark/seed)" }] }, "claude@far": { models: [{ id: "far/one", label: "Far One" }] } } };
vm.createContext(c);
vm.runInContext(process.argv[1] + "\nObject.assign(globalThis, { catalogModelName, modelNameOf, defaultModelName, launchModelChoices, launchEffortOptions });", c);
const claude = { default: "gpt-5.5", default_effort: "high", efforts: ["low", "high", "persistent"], models: [{ id: "gpt-5.5" }, { id: "ark-code-latest", label: "ark-code-latest" }] };
assert.deepEqual([...c.launchModelChoices(claude)].map((m) => m.name), ["默认（gpt-5.5）", "gpt-5.5", "ark-code-latest"], "no name here: its ID, not Codex's name for it");
assert.equal(c.modelNameOf("gpt-5.5", { info: claude, kind: "claude" }), "gpt-5.5");
assert.equal(c.modelNameOf("gpt-5.5"), "GPT-5.5", "an agent not known: any that names it");
assert.equal(c.modelNameOf("relay/ark/seed@box-0123456789", { kind: "claude" }), "seed (ark/seed)", "through its own Magpie");
assert.equal(c.modelNameOf("relay/ark/new@box-0123456789", { kind: "claude" }), "relay/ark/new");
assert.equal(c.modelNameOf("far/one", { kind: "claude" }), "Far One", "on another computer");
assert.equal(c.defaultModelName({ default: "default", models: [] }), "");
const words = (html) => [...html.matchAll(/<option value="([^"]*)"(?: data-short="([^"]*)")?>([^<]*)</g)].map((m) => m.slice(1, 4).join("|"));
assert.deepEqual(words(c.launchEffortOptions(claude, "claude", "").html), ["|high|默认（high）", "low||low", "high||high", "persistent||persistent"]);
assert.deepEqual(words(c.launchEffortOptions({ efforts: ["low"] }, "claude", "").html), ["|默认强度|默认（agent 自己定）", "low||low"], "its default not known");
`, code)
	if err != nil {
		t.Fatalf("names as given: %v\n%s", err, out)
	}
}

// A session's model, effort and permission mode, picked on its page: a restart is asked first, saying what it changes and
// which mode it keeps; a live one is told only what changed, and asked first when nothing would be asked any more. A Claude
// Code's mode alone changes as it runs, and takes a restart only when its session has no such mode.
func TestSwitchRun(t *testing.T) {
	t.Parallel()
	code := cutJS(t, "00-core-api-pickers.js", "  const MAGPIE_SOURCE_RE", "  // A catalog entry's name as its agent") +
		cutJS(t, "07g-project-launch.js", "  const NC_PERM = {", "  const NC_WARN_SVG") +
		cutJS(t, "07g-project-launch.js", "  const launchPermText", "\n\n") +
		"\n" + cutJS(t, "12-agent-view.js", "  const RUN_REST = [", "  // ───────────────────────────── one agent: streams")
	out, err := runNodeScript(t, "", `
const assert = require("node:assert/strict"), vm = require("node:vm");
const els = {}, el = (id) => (els[id] ||= { value: "", innerHTML: "", on: {}, addEventListener(t, f) { this.on[t] = f; } });
const c = { view: "pane", current: "w1:p1", SIDE_PAGE: false, pickOpen: null, location: { hash: "#/p/w1" }, said: [], sent: [], toasts: [], yes: true, fail: null,
  $: el, actsOf: (v) => v?.actions || {}, find: () => c.v, normModelKind: (k) => k, modelInfoResolved: { "claude@": { default: "opus" }, "codex@": {} },
  resolveWorkerRunTuple: (v) => v.run, effectiveAgentStatus: (v) => v.status, copyLang: () => "zh", closePick() {}, syncPick() {}, toast: (m) => c.toasts.push(m), noteLaunch() {}, paneCmd: () => ({ target: "T" }),
  launchEffortOptions: () => ({ effs: ["high"], html: "" }), launchModelOptions: () => "", modelNameOf: (m) => m, effortsFor: () => ["high"], esc: String,
  tx: (k, zh, vars) => zh.replace(/\{(\w+)\}/g, (_, n) => vars[n]), askUser: async (q) => (c.said.push([q.title, q.warn, ...q.text].join("\n")), c.asked?.(), c.yes),
  api: async (_, o) => { c.sent.push(o.body.input); if (c.leave) c.current = "w3:p1"; if (c.fail) throw c.fail; }, launchEarly: async (b) => (c.sent.push(b), { pane_id: "w2:p1" }) };
vm.createContext(c);
vm.runInContext(process.argv[1], c);
const claude = (perm) => ({ kind: "claude", status: "idle", run: ["opus", "high"], perm, actions: { model: "reopen", permissions: ["default", "acceptEdits", "plan", "auto", "bypassPermissions"] } });
const codex = (perm) => ({ kind: "codex", status: "working", run: ["gpt", "high"], perm, actions: { model: "live", permissions: ["auto", "auto-review", "full-access"] } });
async function pick(v, what, beforeChange) {
  Object.assign(c, { v, said: [], sent: [], toasts: [], view: "pane", current: "w1:p1" });
  vm.runInContext("syncRunPicks(find(), true)", c);
  beforeChange?.();
  Object.assign(el("#d-run-" + what[0]), { value: what[1] }).on.change();
  await new Promise((r) => setImmediate(r));
  return [c.said.join(), JSON.stringify(c.sent)];
}
(async () => {
  const live = '{"permission":"plan","live":true}';
  let [said, sent] = await pick(claude("auto"), ["perm", "plan"]);
  assert.deepEqual([said, sent, c.v.perm, el("#d-run-perm").value], ["", "[" + live + "]", "plan", "plan"], "as it runs, nothing to ask");
  assert.deepEqual([c.toasts, el("#d-run-perm").disabled], [["已换成「Plan」"], false]);
  c.fail = new Error("终端停在一个对话框上");
  [said, sent] = await pick(claude("auto"), ["perm", "plan"]);
  assert.deepEqual([said, sent, c.v.perm, el("#d-run-perm").value], ["", "[" + live + "]", "auto", "auto"], "refused: no restart instead");
  assert.deepEqual([c.toasts, el("#d-run-perm").disabled], [["终端停在一个对话框上"], false]);
  c.fail = Object.assign(new Error("要重启才行"), { code: "perm_restart" });
  c.leave = true;
  assert.deepEqual([await pick(claude("auto"), ["perm", "plan"]), c.toasts], [["", "[" + live + "]"], ["要重启才行"]], "on another page by then: told, not asked");
  c.leave = false;
  [said, sent] = await pick(claude("auto"), ["perm", "plan"]);
  assert.match(said, /换成「Plan」？[^]*重启[^]*模型保持「opus · high」/);
  assert.doesNotMatch(said, /重新读|权限|风险/);
  const restart = '[' + live + ',{"model":"opus","effort":"high","permission":"plan"}]';
  assert.equal(sent, restart);
  c.effortsFor = () => [];
  assert.equal((await pick(claude("auto"), ["perm", "plan"]))[1], restart, "its models not read yet: the effort stays");
  c.effortsFor = () => ["high"];
  c.fail = null;
  [said, sent] = await pick(claude("auto"), ["model", "sonnet"]);
  assert.match(said, /换成「sonnet[^]*权限保持「Auto」/);
  assert.equal(sent, '[{"model":"sonnet","effort":"high","permission":"auto"}]');
  [said, sent] = await pick(claude("dontAsk"), ["model", "sonnet"]);
  assert.match(el("#d-run-perm").innerHTML, /^<option value="dontAsk">Don't ask</, "a mode not on offer shows while it is in it");
  assert.match(said, /权限回到启动时的设置/);
  assert.equal(sent, '[{"model":"sonnet","effort":"high","permission":""}]');
  [said, sent] = await pick(claude("auto"), ["perm", "bypassPermissions"]);
  assert.match(said, /都不再问你[^]*重启/);
  assert.equal(sent, '[{"model":"opus","effort":"high","permission":"bypassPermissions"}]');

  assert.deepEqual(await pick(codex("auto"), ["perm", "auto-review"]), ["", '[{"model":"","effort":"","permission":"auto-review"}]']);
  assert.equal(c.v.perm, "auto-review");
  assert.deepEqual(await pick({ ...codex("auto"), backend: "codex" }, ["model", "gpt-x"], () => { c.v.perm = "custom"; }),
    ["", '[{"model":"gpt-x","effort":"","permission":""}]'], "a stale permission picker must not override a custom profile");
  assert.equal(c.v.perm, "custom");
  // Its row came anew while it was asked: the new one shows what was picked.
  c.asked = () => { c.v = codex("auto"); };
  await pick(codex("auto"), ["perm", "full-access"]);
  assert.deepEqual([c.v.perm, el("#d-run-perm").value], ["full-access", "full-access"]);
  c.asked = null;
  c.yes = false;
  [said, sent] = await pick(codex("auto"), ["perm", "full-access"]);
  assert.match(said, /换成「完全访问权限」[^]*都不再问你[^]*下一轮生效/);
  assert.deepEqual([sent, el("#d-run-perm").value], ["[]", "auto"], "declined: nothing sent, the pick goes back");
  assert.equal(el("#d-run-perm").innerHTML.match(/value="[^"]*"|>[^<]+</g).join(" "), 'value="auto" >请求批准< value="auto-review" >帮我批准< value="full-access" >完全访问权限<', "Codex's own words, not Claude Code's");
  // One in a mode no longer offered shows it, and a restart for another model keeps it: its own setting may let it write.
  c.yes = true;
  [said, sent] = await pick({ ...codex("read-only"), status: "idle", actions: { ...codex("").actions, model: "reopen" } }, ["model", "gpt-x"]);
  assert.match(el("#d-run-perm").innerHTML, /^<option value="read-only">只读</);
  assert.match(said, /权限保持「只读」/);
  assert.equal(sent, '[{"model":"gpt-x","effort":"high","permission":"read-only"}]');
  c.yes = false;
  // Another session's page by the time it is declined (leaving is a no): its picks are what shows there.
  c.asked = () => { c.current = "w3:p1"; c.v = codex("read-only"); };
  await pick(claude("auto"), ["model", "sonnet"]);
  assert.deepEqual([JSON.stringify(c.sent), el("#d-run-model").value, el("#d-run-perm").value], ["[]", "gpt", "read-only"]);

  // The agent is still Claude Code. Its Magpie alone lists the models and their efforts, even after clocking out.
  const src = "@dev-box-0123456789", sol = "ark/gpt-6.2-sol" + src, next = "ark/other" + src;
  const v = { ...claude("auto"), run: [sol, "high"] };
  c.asked = null;
  c.yes = true;
  c.modelInfoResolved["claude-dev-box-0123456789@"] = { models: [{ id: sol, label: "Sol 7.5x" }, { id: next, label: "Other" }] };
  c.launchModelOptions = (info) => '<option value="">Default</option>' + (info.models || []).map(m => '<option value="' + m.id + '">' + m.label + '</option>').join("");
  c.effortsFor = (info) => info.models ? ["low"] : ["high"];
  const options = '<option value="' + sol + '">Sol 7.5x</option><option value="' + next + '">Other</option>';
  await pick(v, ["model", next], () => assert.equal(el("#d-run-model").innerHTML, options));
  assert.equal(JSON.stringify(c.sent), JSON.stringify([{ model: next, effort: "", permission: "auto" }]));
  const h = { id: "hist", kind: "claude", model: sol, effort: "high", actions: { resume_settings: { model: true } } };
  c.currentHistory = () => h;
  c.sessionDrafts = { resume: new Map() };
  c.resumePicks = () => c.sessionDrafts.resume.get(h.id)?.input;
  c.syncResumePicks(h);
  assert.equal(el("#x-run-model").innerHTML, options, "an empty model would leave the original Magpie");
  await c.changeResumePicks(next, "high");
  assert.deepEqual([c.resumePicks().model, c.resumePicks().effort], [next, ""]);
})().catch((e) => { console.error(e); process.exit(1); });
`, code)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
