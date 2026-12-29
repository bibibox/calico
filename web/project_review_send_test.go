package web

import "testing"

func TestProjectReviewSend(t *testing.T) {
	t.Parallel()
	const script = `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
const sent = [], src = { kind: "codex", session: "a", machine: "mac" };
const text = "检查两处修改\n1. 标题\n2. 图片";
const pane = { ...src, pane_id: "p", workspace_id: "w", terminal_id: "t", binding: "run", sid: "id", is_agent: true, actions: {send:"prompt"} };
const ext = { ...src, id: "e", sid: "id", binding: "ext-run", actions: {send:"external",via:"daemon"} };
const hist = { ...src, machine: "", id: "h", sid: "id", actions: {send:"resume",resume:["--resume","a"]} };
const rows = { visibleExt: [], visibleHist: [] }, state = { agents: [pane, {...pane,hub:"other"}, {...pane,machine:""}] };
const projUI = { archived: [] };
let worker, result = { delivery:"written", ok:true };
const ctx = vm.createContext({
  Error, state, projUI, archiving:new Set(), projSessKey: JSON.stringify, normTranscriptKind: k => k.toLowerCase(),
  isSystemPane: () => false, liveWorkerOf: () => worker, isCalicoOwned: v => !!v.worker_group,
  actsOf: x => x.actions, tx: (k, fb) => fb, buildCalicoSessionFilter: () => rows, histOnline: () => true, histName: () => "A",
  async api(url, opts) { sent.push(JSON.parse(JSON.stringify({ url, ...opts }))); if (result instanceof Error) throw result; return result; },
});
for (const name of ["00b-session-commands", "07m-project-review-send"]) vm.runInContext(fs.readFileSync("js/" + name + ".js","utf8"),ctx);
const send = (s=src) => ctx.sendProjectReview(s, text);
(async () => {
  await send();
  assert.equal(sent.length, 1);
  assert.equal(sent[0].url, "/api/session/prompt");
  assert.equal(sent[0].local, true);
  assert.match(sent[0].headers["X-Calico-Operation"], /^\d{13}\.[a-f0-9]{32}$/);
  assert.deepEqual(sent[0].body, {target:{sid:"id",binding:"run",machine:"mac",pane_id:"p",workspace_id:"w",terminal_id:"t"},input:{text}});
  projUI.archived = [src];
  await assert.rejects(send(), {reviewRefused:true});
  projUI.archived = [];
  state.agents.push({...pane,pane_id:"ambiguous"});
  await assert.rejects(send());
  state.agents.pop();
  pane.worker_group = "project";
  await assert.rejects(send());
  assert.equal(sent.length, 1, "archived, ambiguous or missing worker run");
  worker = { id:"job",worker_run:"r",pane_id:"p" };
  await send();
  assert.equal(sent[1].body.target.worker_id, "job");
  assert.equal(sent[1].body.target.worker_run, "r");
  state.agents = [{...pane,hub:"peer"}];
  rows.visibleExt = [ext];
  result = { delivery:"confirmed",ok:true };
  await send();
  assert.equal(sent[2].url, "/api/session/external-send");
  assert.equal(sent[2].body.target.binding, "ext-run");
  assert.equal(sent[2].body.target.via, "daemon");
  rows.visibleExt = [];
  rows.visibleHist = [hist];
  await assert.rejects(send(), "same native id, another machine");
  result = { delivery:"written",sent:true };
  await send(hist);
  assert.equal(sent[3].url, "/api/session/resume-send");
  assert.deepEqual(sent[3].body.input, {prompt:text, label:"A"});
  assert.equal(sent[3].body.target.session, "a");
  const bad = [{sent:false,delivery:"written"}, {delivery:"accepted",starting:true}, {delivery:"unknown"}, {}, {sent:true,delivery:"held"},
    {sent:true,delivery:"written",note:"check first"}, {sent:true,delivery:"written",warning:"check first"},
    Object.assign(new Error("offline"), {transient:true}), Object.assign(new Error("timeout"), {status:504})];
  for (result of bad) await assert.rejects(send(hist), err => !err.reviewRefused);
  assert.equal(sent.length, 4 + bad.length, "no retries");
  result = Object.assign(new Error("target changed"), {status:409});
  await assert.rejects(send(hist), {reviewRefused:true});
  result = {delivery:"rejected"};
  await assert.rejects(send(hist), {reviewRefused:true});
})().catch(e=>{console.error(e);process.exitCode=1});
`
	if out, err := runNodeScript(t, ".", script); err != nil {
		t.Fatalf("project review send: %v\n%s", err, out)
	}
}
