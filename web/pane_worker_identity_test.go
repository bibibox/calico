package web

import (
	"strings"
	"testing"
)

// Which worker a pane is, on evidence only (04's findWorkerForPane, as the Hub binds one), and with it which panes are
// Calico's (02's isCalicoOwned) and where a worker's name leads (01's paneOf), the real code: a handle never ties a
// personal session the Hub marks (duty), a linked Hub's pane, a pane on another machine or a worker's other pane to
// it, nor a reused pane id to its earlier worker for another conversation or handle, nor its pane id and conversation
// to a pane of another agent (11a's transcriptKindOf: a TUI plugin its machine declares as a native CLI is that CLI)
// or machine. An unmarked pane under the handle of a live worker on its machine stays Calico's, as the Hub keeps it
// out of personal lists, yet opens as no worker's; on another machine it is not.
func TestPaneWorkerIdentity(t *testing.T) {
	t.Parallel()
	src := ""
	for _, f := range []string{"01-auth-state-notify.js", "02-sidebar-routing.js", "04-calico-chat.js", "18a-worker-drawer-stub.js", "00-core-api-pickers.js", "11a-ext-history.js"} {
		b, err := rawFS.ReadFile("js/" + f)
		if err != nil {
			t.Fatal(err)
		}
		src += string(b)
	}
	cut := func(from, until string) string {
		i := strings.Index(src, from)
		j := strings.Index(src[max(i, 0):], until)
		if i < 0 || j < 0 {
			t.Fatalf("js: %q … %q not found", from, until)
		}
		return src[i : i+j]
	}
	script := "const ROUTER = \"calico\";\nlet sup = { workers: [] }, state = { agents: [] };\n" +
		cut("  let _agentByNameCache", "  const isActiveWorker = ") + cut("  const isCalicoOwned = ", "  const isOffDuty = ") +
		cut("  var _allKnownWorkersCache = null;", "  const _goalTaskCache") +
		cut("  function normTranscriptKind(", "  // An outside session's listing") +
		cut("  const pluginCatalogByMachine = ", "  const pluginById = ") + cut("  function transcriptKindOf(", "  const transcriptKey = ") +
		paneWorkerChecks
	out, err := runNodeScriptOutput(t, "", script)
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("pane worker identity: %v\n%s", err, out)
	}
}

const paneWorkerChecks = `
const assert = require("node:assert/strict");
const W = (x) => ({ name: "fix", kind: "claude", machine: "", pane_id: "w1:p1", session: "w-1", status: "working", created_at: "2026-12-19T03:00:00Z", ...x });
const P = (x) => ({ is_agent: true, kind: "claude", machine: "", name: "fix", pane_id: "w1:p1", session: "w-1", status: "working", ...x });
const run = W();
sup = { workers: [run] };
// [the worker it is, the live one it opens as, Calico's]
const who = (v) => [findWorkerForAgent(v) === run, liveWorkerOf(v) === run, isCalicoOwned(v)];
assert.deepEqual(who(P()), [true, true, true], "the worker's own pane");
assert.deepEqual(who(P({ session: "" })), [true, true, true], "its own pane before its session shows");
assert.deepEqual(who(P({ pane_id: "w2:p1", session: "mine-1", duty: "on" })), [false, false, false], "a marked personal session under its handle, another pane and session");
assert.deepEqual(who(P({ duty: "on" })), [false, false, false], "marked personal, even on its pane id");
for (const v of [P({ pane_id: "w3:p1", session: "lookalike" }), P({ pane_id: "w3:p1", session: "" }), P({ session: "other" }), P({ kind: "codex" })]) {
  assert.deepEqual(who(v), [false, false, true], "unmarked under its handle on its machine: Calico's, no worker's: " + v.pane_id + " " + v.session + " " + v.kind);
}
// Another machine, by its own field or its pane id's @ suffix: the handle says nothing there, even on its pane id and conversation.
for (const v of [P({ pane_id: "w1:p1@mbp", machine: "mbp" }), P({ pane_id: "w1:p1@mbp", machine: "" }), P({ machine: "mbp" })]) {
  assert.deepEqual(who(v), [false, false, false], "its handle on another machine: " + v.pane_id + " " + v.machine);
}
assert.deepEqual(who(P({ name: "claude-3", session: "other" })), [false, false, false], "its pane id, another handle's conversation");
// One agent under either name; a worker with no machine of its own is on its pane id's.
sup = { workers: [W({ kind: "antigravity", machine: "", pane_id: "w1:p1@mbp" })] };
assert.equal(findWorkerForAgent(P({ kind: "agy", pane_id: "w1:p1@mbp", machine: "mbp" })), sup.workers[0], "agy is antigravity, on its pane's machine");
// A TUI plugin its own machine declares as a native CLI (detect_as) runs that CLI: its pane shows that agent. Never
// by its name undeclared, nor by another machine's declaration.
const plug = W({ kind: "minimax-claude", pane_id: "w1:p1@mbp", machine: "mbp" }), plugPane = P({ pane_id: "w1:p1@mbp", machine: "mbp" });
sup = { workers: [plug] };
pluginCatalogByMachine.set("", { plugins: [{ id: "minimax-claude", protocol: "tui", detect_as: "claude" }] });
assert.equal(findWorkerForAgent(plugPane), null, "a plugin declared on another machine, not on its own");
pluginCatalogByMachine.set("mbp", { plugins: [{ id: "minimax-claude", protocol: "tui", detect_as: "claude" }] });
assert.deepEqual([findWorkerForAgent(plugPane), liveWorkerOf(plugPane)], [plug, plug], "a plugin its machine declares claude, on its claude pane");
assert.equal(findWorkerForAgent({ ...plugPane, kind: "codex" }), null, "not a pane of another agent");
pluginCatalogByMachine.clear();
sup = { workers: [run] };
for (const v of [P({ hub: "b" }), P({ hub: "b", pane_id: "w1:p1!b", machine: "!b" })]) {
  assert.deepEqual(who(v), [false, false, false], "a linked Hub's pane under its handle: " + v.pane_id);
}
assert.deepEqual(who(P({ name: "calico" })), [false, false, true], "the router");

// A live worker before it lists a pane or conversation: only a pane the Hub marks a worker's, on its machine; its
// handle alone binds nothing.
const born = W({ name: "new", pane_id: "", session: "" });
sup = { workers: [run, born] };
assert.equal(findWorkerForAgent(P({ name: "new", pane_id: "w4:p1", session: "", worker_group: "active" })), born, "a marked pane before it lists one");
assert.deepEqual([findWorkerForAgent(P({ name: "new", pane_id: "w4:p1", session: "" })), findWorkerForAgent(P({ name: "new", pane_id: "w4:p1", session: "mine-2" }))],
  [null, null], "its handle alone, no conversation known or one of its own");
assert.equal(findWorkerForAgent(P({ name: "new", pane_id: "w4:p1@mbp", machine: "mbp", session: "", worker_group: "active" })), null, "not on another machine");

// An ended worker: its own pane and conversation, never its pane id reused.
const old = W({ ended: true, status: "done", session: "old" });
sup = { workers: [old] };
assert.equal(findWorkerForAgent(P({ session: "old" })), old, "its own pane and conversation");
assert.equal(findWorkerForAgent(P({ session: "" })), old, "its handle on its pane, the conversation not known yet");
assert.equal(findWorkerForAgent(P({ name: "claude-3", session: "" })), null, "its pane id under another handle");
assert.equal(findWorkerForAgent(P({ session: "new" })), null, "its pane id and handle, another conversation");
assert.equal(liveWorkerOf(P({ session: "old" })), null, "it opens as no live worker");
assert.equal(findWorkerForPane("w1:p1"), old, "a bare pane id (a worker link's) is the worker that had it");

// A worker's name leads to its pane: never a marked personal session's or a linked Hub's under that handle.
sup = { workers: [run] };
state = { agents: [P({ pane_id: "w2:p1", session: "mine-1", duty: "on" }), P({ hub: "b", pane_id: "w1:p1!b" }), P()] };
assert.equal(paneOf("fix"), "w1:p1");
process.stdout.write("ok");
`
