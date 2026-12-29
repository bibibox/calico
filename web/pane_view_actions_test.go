package web

import (
	"strings"
	"testing"
)

// What a pane's actions open, the real code: a pane they give only its terminal (terminal, no read) shows its
// terminal yet stays an agent's (12's termView: never a shell's composer), one they say nothing of keeps its chat,
// and a message never goes to an agent's terminal without its prompt (20's sendMessageToPane). The Worker drawer
// (18's wdActs) takes its run's word only as far as its pane, as listed now, bears it out. What goes out is 00b's
// session command on the pane's run (and the drawer's worker run), as this Hub's API takes it.
func TestPaneViewAndWorkerDrawerActions(t *testing.T) {
	t.Parallel()
	src := ""
	for _, f := range []string{"00b-session-commands.js", "01-auth-state-notify.js", "12-agent-view.js", "18-worker-drawer.js", "18a-worker-drawer-stub.js", "20-input-menus-boot.js", "04-calico-chat.js"} {
		b, err := rawFS.ReadFile("js/" + f)
		if err != nil {
			t.Fatal(err)
		}
		src += strings.ReplaceAll(string(b), "__S.", "")
	}
	cut := func(from, until string) string {
		i := strings.Index(src, from)
		j := strings.Index(src[max(i, 0):], until)
		if i < 0 || j < 0 {
			t.Fatalf("js: %q … %q not found", from, until)
		}
		return src[i : i+j]
	}
	script := paneViewStubs +
		cut("  function rowHub(", "  // ───────────────────────────── auth") +
		cut("  const NO_ACTS = ", "  // A linked Hub's lists come straight") +
		cut("  const isKnownAgentPane = ", "  function applyMode()") +
		cut("  function wdActs() {", "  function syncWorkerComposerUI()") + cut("  function wdRun() {", "  function normTranscriptKind(") +
		cut("  const SEQ = {", "  const sendKeys = ") +
		cut("  function liveWorkerOf(", "  // A live worker's handle") +
		paneViewChecks
	out, err := runNodeScriptOutput(t, "", script)
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("pane view actions: %v\n%s", err, out)
	}
}

const paneViewStubs = `
const assert = require("node:assert/strict");
let state = { ok: true, agents: [], shells: [] }, current = "p", view = "pane", mode = "chat", devMode = false;
let wdPaneId = "", supW = null, paneWorker = null, hubs = [];
const calls = [];
const prefs = { devMode: () => devMode };
const find = (id) => state.agents.find((a) => a.pane_id === id) || state.shells.find((a) => a.pane_id === id);
const findWorkerForPane = () => paneWorker, isActiveWorker = (w) => !!w && !w.ended, isLaunchStub = () => false;
const resolveWorkerContext = () => ({ supW });
const tx = (k, fb) => fb, setLocalState = () => {}, renderSide = () => {}, toast = (m) => calls.push(["toast", m]);
const paneURL = (id, rest) => "/api/panes/" + encodeURIComponent(id) + "/" + rest;
// This Hub's API: each request's path and body as sent (heads: its headers), answered by apiReply.
const heads = [];
let apiReply = () => ({});
const api = async (url, o = {}) => { calls.push([url, JSON.parse(JSON.stringify(o.body))]); heads.push(o.headers); return apiReply(url, o); };
const askUser = async () => true;
`

const paneViewChecks = `
const plain = (v) => JSON.parse(JSON.stringify(v));
const T = { terminal: true, interrupt: true };
const show = (v) => {
  state = { ok: true, agents: v.is_agent === false ? [] : [{ pane_id: "p", ...v }], shells: v.is_agent === false ? [{ pane_id: "p", ...v }] : [] };
  return [curMode(), isShell()];
};
assert.deepEqual(show({ is_agent: true, kind: "aider", actions: { ...T, approve: true, send: "prompt" } }), ["screen", false], "terminal only: its terminal, still an agent's pane");
assert.deepEqual(show({ is_agent: true, kind: "codex", actions: { ...T, read: true, approve: true, send: "prompt" } }), ["chat", false], "it reads: its chat");
assert.deepEqual(show({ is_agent: true, kind: "codex" }), ["chat", false], "no actions said: never taken for a shell");
assert.deepEqual(show({ is_agent: true, kind: "codex", actions: { read: true } }), ["chat", false], "stale: it still reads");
assert.deepEqual(show({ is_agent: false, actions: T }), ["screen", true], "a shell as before");
paneWorker = { name: "fix" };
assert.deepEqual(show({ is_agent: false, actions: T }), ["chat", false], "a live worker's pane, a bare shell while it starts: its chat as before");
paneWorker = null;
detailPeekMode = "screen";
assert.equal(show({ is_agent: true, actions: { ...T, read: true } })[0], "screen", "the human's peek at a reading pane's terminal stays");
detailPeekMode = "";
devMode = true; mode = "log";
assert.equal(show({ is_agent: true, actions: { read: true, send: "prompt" } })[0], "chat", "no terminal: a developer default never opens its log");
assert.equal(show({ is_agent: true, actions: T })[0], "log", "dev mode keeps its own pick");
mode = "chat";
assert.equal(show({ is_agent: true, actions: T })[0], "screen", "dev mode's chat is no view for it");
devMode = false;

// The Worker drawer: its live run's word, as far as its pane's own bears it out.
const run = { id: "wk-1", worker_run: "wk-1/run-3", name: "fix", pane_id: "w1:p1", actions: { read: true, terminal: true, interrupt: true, approve: true, send: "worker" } };
const row = { pane_id: "w1:p1", workspace_id: "w1", terminal_id: "t1", sid: "sid-1", binding: "run-1", is_agent: true };
const pane = (actions) => { state = { ok: true, agents: [{ ...row, actions }], shells: [] }; return plain(wdActs()); };
const live = { read: true, ...T, approve: true, send: "prompt", echo: true };
wdPaneId = "w1:p1"; supW = run;
assert.deepEqual(pane(live), run.actions, "a pane that takes them: its run's word");
assert.deepEqual(pane({ read: true }), { read: true }, "its pane gone stale: reading only, whatever the Worker list still says");
assert.deepEqual(pane(T), { read: true, ...T }, "a bare shell for now: keys, no message");
supW = { ...run, actions: { read: true } };
assert.deepEqual(pane(live), { read: true }, "a run read only stays so");
supW = { ...run, ended: true };
assert.deepEqual(pane(T), T, "an ended run: the pane's own");
// What the drawer acts on: the pane's run as listed, and the worker run live on it, never an ended one or another pane's.
const at = { sid: "sid-1", binding: "run-1", machine: "", pane_id: "w1:p1", workspace_id: "w1", terminal_id: "t1" };
const wt = { ...at, worker_id: "wk-1", worker_run: "wk-1/run-3" };
assert.deepEqual(plain(wdCmd()), { hub: null, target: at }, "an ended run: the pane alone");
supW = { ...run, pane_id: "w2:p1" };
assert.deepEqual(plain(wdCmd()), { hub: null, target: at }, "a run on another pane: the pane alone");
supW = run;
assert.deepEqual(plain(wdCmd()), { hub: null, target: wt }, "the live run on it");
wdPaneId = "gone";
assert.equal(wdActs(), NO_ACTS);

(async () => {
  // An agent shown as its terminal takes no message without its prompt: never typed in as a shell's would be.
  state = { ok: true, agents: [{ ...row, pane_id: "p", actions: { ...T, approve: true } }], shells: [] };
  await assert.rejects(sendMessageToPane("p", "hi"), /不能从这里发送/);
  assert.deepEqual(calls, [], "nothing sent");
  state.agents[0].actions = { ...T, approve: true, send: "prompt" };
  await sendMessageToPane("p", "hi");
  assert.deepEqual(calls, [["/api/session/prompt", { target: { ...at, pane_id: "p" }, input: { text: "hi" } }]], "into its prompt, named by the pane's run");
  // A shell's terminal (no conversation, no run of one): typed in, Enter after it, named by its terminal.
  calls.length = 0;
  state = { ok: true, agents: [], shells: [{ pane_id: "s1", workspace_id: "w5", terminal_id: "t5", is_agent: false, actions: T }] };
  await sendMessageToPane("s1", "ls");
  assert.deepEqual(calls, [["/api/session/text", { target: { machine: "", pane_id: "s1", workspace_id: "w5", terminal_id: "t5" }, input: { text: "ls", enter: true } }]]);
  // The drawer's message and keys, as 18 sends them: the pane's run and the worker run live on it, taken as the user acts.
  calls.length = 0;
  state = { ok: true, agents: [{ ...row, actions: live }], shells: [] };
  wdPaneId = "w1:p1";
  const v = find(wdPaneId), w = wdRun();
  await sendMessageToPane(wdPaneId, "go on", undefined, v, w);
  await typeIntoSpecificPane(v, "\x03", w);
  assert.deepEqual(calls, [["/api/session/prompt", { target: wt, input: { text: "go on" } }], ["/api/session/keys", { target: wt, input: { keys: ["ctrl+c"] } }]]);
  // The full-screen pane's composer (20's beforeSend): the worker run live on the pane as listed when sent.
  calls.length = 0;
  paneWorker = run;
  const fv = find("w1:p1");
  await sendMessageToPane("w1:p1", "next", undefined, fv, liveWorkerOf(fv));
  assert.deepEqual(calls, [["/api/session/prompt", { target: wt, input: { text: "next" } }]], "a full-screen worker pane: its run and the worker run on it");

  // A composer's delivery: its operation id on this Hub's command (X-Calico-Operation), the same for the one request;
  // cleared on the user's word, a new one. Never on keys typed into the terminal, nor on a linked Hub's command.
  const OP = /^\d{13}\.[0-9a-f]{32}$/, op = newOpId();
  assert.match(op, OP);
  assert.notEqual(newOpId(), op);
  calls.length = 0; heads.length = 0; paneWorker = null;
  let asks = 0;
  apiReply = () => { if (asks++ === 0) throw Object.assign(new Error("输入框里有字"), { status: 409, code: "input_pending", data: { delivery: "rejected" } }); return { ok: true, delivery: "written" }; };
  const r = await sendMessageToPane("w1:p1", "清空再发", () => true, v, null, op);
  assert.equal(r.delivery, "written");
  assert.deepEqual(calls.map(([u, b]) => [u, b.input]), [["/api/session/prompt", { text: "清空再发" }], ["/api/session/prompt", { text: "清空再发", clear: true }]]);
  assert.equal(heads[0]["X-Calico-Operation"], op);
  assert.match(heads[1]["X-Calico-Operation"], OP);
  assert.notEqual(heads[1]["X-Calico-Operation"], op, "cleared and sent again on the user's word: another operation");
  apiReply = () => ({ ok: true });
  await typeIntoSpecificPane(v, "\r");
  assert.equal(heads.at(-1), undefined, "typed into the terminal: no operation");
  const enter = newOpId();
  await sendMessageToPane("w1:p1", "", () => true, v, null, enter);
  await sendChain;
  assert.deepEqual([calls.at(-1)[1].input, heads.at(-1)], [{ keys: ["enter"] }, { "X-Calico-Operation": enter }], "an Enter sent from the composer is one");
  await sessionCommand({ hub: { key: "h1", url: "https://h1" }, target: { pane_id: "p9" } }, "prompt", { text: "hi" }, newOpId());
  assert.equal(heads.at(-1), undefined, "a linked Hub's goes through its public API as ever");
  await assert.rejects(sendMessageToPane("gone", "hi", () => true, undefined, null, newOpId()), /不能从这里发送/, "a delivery never looks its pane up again");
  // What the Hub says of it settles it: an answer it can't vouch for throws; no answer at all is unknown, never refused.
  const settled = async (reply) => {
    apiReply = reply;
    try { await sessionCommand(paneCmd(v), "prompt", { text: "x" }, newOpId()); return "resolved"; } catch (e) { return e.delivery; }
  };
  assert.equal(await settled(() => ({ ok: true, delivery: "held", note: "被扣住了" })), "resolved", "held: taken, its own word kept");
  assert.equal(await settled(() => ({ delivery: "unknown" })), "unknown");
  assert.equal(await settled(() => ({ delivery: "rejected", error: "换了" })), "rejected");
  assert.equal(await settled(() => ({})), "unknown", "a 200 whose body couldn't be read (api()'s {}): never taken as sent");
  assert.equal(await settled(() => { throw new Error("网络连接中断"); }), "unknown", "no answer came");
  assert.equal(await settled(() => { throw Object.assign(new Error("x"), { status: 500, data: {} }); }), "unknown", "a 5xx saying nothing of it (a gateway's 504 too): never refused");
  assert.equal(await settled(() => { throw Object.assign(new Error("x"), { status: 409, data: {} }); }), "rejected", "a 409 saying nothing of it: refused as before");
  assert.equal(await settled(() => { throw Object.assign(new Error("x"), { status: 502, data: { delivery: "written" } }); }), "written", "the Hub's word wins");
  assert.equal(await settled(() => { throw Object.assign(new Error("x"), { status: 500, data: { delivery: "rejected" } }); }), "rejected", "a 5xx saying it never went in: refused");
  console.log("ok");
})().catch((err) => { console.error(err); process.exit(1); });
`
