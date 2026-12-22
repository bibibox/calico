package web

import (
	"os"
	"path/filepath"
	"testing"
)

// A view report's reply hands the rows the countdown the Hub now runs, and 提前下班 first waits for the reports
// still on their way: leaving a session and clocking out of it at once sends the countdown the leave started,
// not the row's older one the Hub refuses; an older reply (from before a later round) leaves the row be.
func TestDutyViewReplyClocksOutOfTheCurrentCountdown(t *testing.T) {
	t.Parallel()
	tmpJS := filepath.Join(t.TempDir(), "app.js")
	if err := os.WriteFile(tmpJS, AppJS(), 0o600); err != nil {
		t.Fatal(err)
	}
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
const src = fs.readFileSync(process.argv[1], "utf8");
function extractFn(name) {
  const idx = src.indexOf("function " + name + "(");
  assert.ok(idx >= 0, "missing " + name);
  let b = 0;
  for (let i = src.indexOf("{", src.indexOf(")", idx)); i < src.length; i++) {
    if (src[i] === "{") b++;
    else if (src[i] === "}" && --b === 0) return src.slice(idx, i + 1);
  }
  throw new Error("unterminated " + name);
}
const at = (m) => new Date(Date.UTC(2026, 11, 14, 3, m)).toISOString();
const calls = [], pending = [], toasts = [];
const btn = { dataset: { dutyPane: "x:cx", since: at(20), from: String(Date.parse(at(20))), end: String(Date.parse(at(50))), name: "cx" }, disabled: false };
let viewing = "";
const ctx = vm.createContext({
  performance, UNDO_CLOCK_OUT_MS: 6000, DUTY_MOON: "<svg></svg>", viewReports: Promise.resolve(),
  api: (url, o) => { calls.push(url + " " + JSON.stringify(o.body)); return new Promise((res, rej) => pending.push({ res, rej })); },
  document: { querySelectorAll: () => [btn] }, toValidTs: (s) => Date.parse(s) || 0,
  dutyViewing: () => viewing, hideDutyTip: () => {}, loadExternal: () => {}, toast: (m) => toasts.push(m), tx: (k, fb) => fb,
});
vm.runInContext([extractFn("reportPaneView"), extractFn("adoptDuty"), "async " + extractFn("clockOutEarly")].join("\n") + "\n;globalThis.__t = { reportPaneView, adoptDuty, clockOutEarly };", ctx);
const T = ctx.__t, flush = () => new Promise((r) => setImmediate(r)), since = () => JSON.parse(calls.at(-1).split(" ")[1]).since;

(async () => {
  // Left, its leave report still on its way: the click waits for it, then clocks out of what it started.
  T.reportPaneView("x:cx", true);
  let done = T.clockOutEarly(btn);
  await flush();
  assert.deepEqual(calls, ['/api/viewing {"pane":"x:cx"}'], "the clock-out waits for the leave");
  pending.shift().res({ ok: true, away: at(30), off_at: at(60) });
  await flush();
  assert.equal(calls.at(-1).startsWith("/api/off-duty"), true);
  assert.equal(since(), at(30), "it sends the countdown the leave started");
  assert.equal(Number(btn.dataset.end), Date.parse(at(60)), "and the row's tip tells it");
  pending.shift().res({ ok: true, early: at(31) });
  await done;

  // A late reply older than the row's countdown (a later round's), or another session's, changes nothing.
  T.adoptDuty("x:cx", { away: at(25), off_at: at(55) });
  T.adoptDuty("x:other", { away: at(40), off_at: at(70) });
  assert.equal(btn.dataset.since, at(30));

  // Shown: it asks for the countdown the Hub runs now, and a failed report still lets the clock-out go.
  viewing = "x:cx";
  btn.disabled = false;
  T.reportPaneView("x:cx");
  done = T.clockOutEarly(btn);
  pending.shift().rej(new Error("offline"));
  await flush();
  assert.deepEqual(calls.slice(-2), ['/api/viewing {"pane":"x:cx"}', '/api/viewing {"pane":"x:cx"}'], "a beat on its way, then its own report");
  pending.shift().res({ ok: true, away: at(32), off_at: at(62) });
  await flush();
  assert.equal(since(), at(32), "the countdown its own report names");
  pending.shift().res({ ok: true, early: at(33) });
  await done;
  assert.deepEqual(toasts, ["「{name}」已提前下班", "「{name}」已提前下班"]);
})().catch((e) => { console.error(e); process.exit(1); });
`
	if out, err := runNodeScript(t, ".", script, tmpJS); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
