package web

import (
	"os"
	"path/filepath"
	"testing"
)

// The sub-agents beside a personal chat (12i): who shows and under whom, the lines between them, what is said of each,
// and which messages between them are new.
func TestAgentGraph(t *testing.T) {
	t.Parallel()
	tmpJS := filepath.Join(t.TempDir(), "app.js")
	if err := os.WriteFile(tmpJS, inlinedAppJS(t), 0o600); err != nil {
		t.Fatal(err)
	}
	script := `
const assert = require("node:assert/strict");
const fs = require("node:fs");
const vm = require("node:vm");
const src = fs.readFileSync(process.argv[1], "utf8"), i18n = fs.readFileSync("i18n.js", "utf8");
const extractFn = (name) => { const i = src.indexOf("\n  function " + name + "("); assert.ok(i >= 0, name); return src.slice(i + 1, src.indexOf("\n  }\n", i) + 4); };
const later = []; // what a timer would run
let calm = true, arrive, sent; // reduced motion; what a fish on its way does once there; the last one
const kept = new Map(); // what this browser keeps
const page = { hidden: false, activeElement: null, createElementNS: () => ({ style: {}, setAttribute() {}, remove() {}, getTotalLength: () => 3, getPointAtLength: (y) => ({ x: 0, y }),
    animate(frames) { sent = { html: this.innerHTML, way: this.style, frames }; return { finished: { then(ok) { arrive = ok; } } }; } }) };
const ctx = vm.createContext({
  tx: (k, fb, v) => fb.replace(/\{(\w+)\}/g, (_, n) => v[n]), tlFormatDurMs: () => "8s", setText: (e, x) => { e.textContent = x; },
  firstCleanThreadLine: (x) => x.split("\n")[0].replace(/[*#]/g, "").trim(),
  esc: (x) => String(x ?? "").replace(/[&<>"]/g, (c) => "&#" + c.charCodeAt(0) + ";"), formatCalendarTimeCompact: () => "03:25", sessEnded: (c) => !!c.ended,
  document: page, store: { get: (k, d) => kept.get(k) ?? d, set: (k, v) => kept.set(k, v) }, sessSubOpen: () => null,
  prefersReducedMotion: () => calm, setTimeout: (fn, ms, ...a) => { later.push(() => fn(...a)); },
});
vm.runInContext(fs.readFileSync("js/12i-agent-graph.js", "utf8") + ["sessStandsOut", "sessSubStatus", "tlPhasePhrase", "hashField", "computeDualTextHash", "fnv1aFold", "djb2Fold"].map(extractFn).join("\n")
  + ";globalThis.T = { mountGraph, forgetGraph, graphRows, graphHTML, drawGraph, readSub, sendSubNote, writeGraph, subDoing, subMail, subGist };", ctx);
const T = ctx.T, plain = (x) => JSON.parse(JSON.stringify(x));
const sub = (id, status, at, more = {}) => ({ id, name: "Sub " + id, type: "general-purpose", status, started_at: at, changed_at: at, ...more });
const card = (subagents, more = {}) => { const c = { ov: { subagents, turns: [{ started_at: 0 }] }, open: {}, ...more }; T.forgetGraph(c); return c; };
// "b<a" stands under a; a dot before it for each lane further in.
const who = (c) => { const g = T.graphRows(c); return [g.rows.map((r) => ".".repeat(r.d) + r.s.id + (r.of && "<" + r.of)).join(" "), g.hid.live, g.hid.over]; };

// In the order they came, whatever the hub's, how each stands or when it ended.
const c = card([sub("c", "running", 3), sub("a", "running", 1), sub("d", "done", 4, { changed_at: 9 }), sub("b", "running", 2), sub("e", "done", 2, { changed_at: 8 })]);
assert.deepEqual(who(c), ["a b e c d", 0, 0]);
// One a sub-agent made is under its maker, theirs under it in turn; past the last lane they stand beside it.
const kids = card([sub("a", "running", 1), sub("m", "running", 2), sub("n", "running", 6), sub("k", "running", 3, { parent: "m" }), sub("g", "running", 4, { parent: "k" }), sub("o", "done", 5, { parent: "g" })]);
assert.deepEqual(who(kids), ["a m .k<m ..g<k ..o<k n", 0, 0]);
assert.deepEqual(who(card([sub("o", "running", 5, { parent: "gone" })])), ["o", 0, 0], "its maker not listed");
assert.equal(who(card([sub("x", "running", 1, { parent: "y" }), sub("y", "running", 2, { parent: "x" })]))[0], "", "a loop is never told of; it ends");

// Many running: the first ones, till unfolded; the row for one more takes what that one would.
const abc = ["a", "b", "c", "d", "e", "f"], many = card(abc.map((id, i) => sub(id, "running", i + 1)));
assert.deepEqual(who(many), ["a b c d", 2, 0]);
assert.match(T.graphHTML(many).html, /data-fold="live" aria-expanded="false" [^]*?>还有 2 个在忙<span/);
many.open.live = true;
assert.deepEqual(who(many), ["a b c d e f", 0, 0]);
assert.match(T.graphHTML(many).html, /data-fold="live" aria-expanded="true" [^]*?>收起<\/span>/);
many.ov.subagents.pop(); many.open = {};
assert.deepEqual(who(many), ["a b c d e", 0, 0]);
assert.ok(!T.graphHTML(many).html.includes("data-fold"));

// Many over: the latest, whoever still runs, and those that failed since my last message. One whose maker is folded is
// under the next one up that shows.
const old = card([...abc.map((id, i) => sub(id, "done", i + 1)), sub("r", "running", 9, { parent: "a" })]);
assert.deepEqual(who(old), ["f r", 0, 5]);
assert.match(T.graphHTML(old).html, /data-fold="over" aria-expanded="false" [^]*?>更早的 5 个已结束<span/);
old.open.over = true;
assert.deepEqual(who(old), ["a .r<a b c d e f", 0, 0]);
assert.match(T.graphHTML(old).html, /data-fold="over" aria-expanded="true" [^]*?>收起已结束的<\/span>/);
old.open = {};
old.ov.subagents[1].status = "error"; old.ov.subagents[2].status = "stopped";
assert.deepEqual(who(old), ["b f r", 0, 4]);
old.ov.turns = [{ started_at: 5 }];
assert.deepEqual(who(old), ["f r", 0, 5], "a failure from before my last message");
assert.deepEqual(who(card(["a", "b", "c", "d"].map((id, i) => sub(id, i < 2 ? "error" : "done", i + 1)))), ["a b c d", 0, 0], "a row for one takes what that one would");
// On a log that has ended none is said to run.
const past = card([sub("a", "running", 1), sub("b", "done", 2)], { ended: true });
assert.deepEqual(who(past), ["a b", 0, 0]);
assert.ok(!T.graphHTML(past).html.includes("is-running") && T.graphHTML(past).html.includes('is-sub is-over" data-sub="a"'));

// The lines: a branch off its maker's lane for each one out, a quarter of a circle into its cheek; one done is back on
// that lane, its branch there only to be taken in. Each way starts at the main agent.
const lines = (c) => {
  const g = T.graphHTML(c), svg = g.html.match(/<svg[^]*?<\/svg>/)[0];
  const of = (id, cls) => svg.match(new RegExp('<path class="ag-line is-(\\w+) ' + cls + '" data-of="' + id + '" pathLength="1" d="([^"]*)"'))?.slice(1).join(" ");
  const cats = [...svg.matchAll(/<g class="ag-cat is-(\w+)" data-of="(\w*)" transform="translate\((\d+) (\d+)\)/g)].map((m) => m[2] + ":" + m[1] + "@" + m[3] + "," + m[4]).join(" ");
  const stems = [...svg.matchAll(/<path class="ag-line is-(\w+)" d="([^"]*)"/g)].map((m) => m[1] + " " + m[2]);
  const pads = [...g.html.matchAll(/data-sub="(\w+)"[^>]*? style="padding-left:(\d+)px"/g)].map((m) => m[1] + m[2]).join(" ");
  return { svg, ways: plain([...g.ways]), of, cats, stems, pads };
};
const two = lines(card([sub("a", "running", 1), sub("k", "done", 2, { parent: "a" })]));
assert.equal(two.of("a", "ag-off"), "running M12 34V34a8 8 0 0 0 8 8H28");
assert.equal(two.of("k", "ag-back"), "done M28 78V78a8 8 0 0 0 8 8H44");
assert.equal(two.cats, "a:running@28,42 k:done@28,86 :main@12,14");
assert.deepEqual(two.stems, ["main M12 14V34", "running M28 42V86"], "each line as far as the last on it");
assert.deepEqual(two.ways, [["", "M12 14V14"], ["a", "M12 14V14V34a8 8 0 0 0 8 8H28"], ["k", "M12 14V14V34a8 8 0 0 0 8 8H28V86"]]);
assert.equal(two.pads, "a42 k42", "the words after the head");
// One done waits on its branch for what it made; back, what it made hangs off it still, to show whose it is.
const wait = lines(card([sub("a", "done", 1), sub("k", "done", 2, { parent: "a" }), sub("g", "running", 3, { parent: "k" })]));
assert.equal(wait.cats, "a:done@28,42 k:done@44,86 g:running@60,130 :main@12,14");
const both = lines(card([sub("a", "done", 1), sub("k", "done", 2, { parent: "a" })]));
assert.equal(both.cats, "a:done@12,42 k:done@28,86 :main@12,14");
assert.deepEqual([both.stems, both.pads], [["main M12 14V42", "done M12 42V78"], "a26 k42"]);
// So it does for one that is folded.
const far = card([sub("a", "done", 1), ...abc.slice(1).map((id, i) => sub(id, "running", i + 2)), sub("z", "running", 9, { parent: "a" })]);
assert.ok(!who(far)[0].includes("z") && lines(far).cats.startsWith("a:done@28,42 "));
// One that failed or was stopped, or whose end is not told, stays out.
const bad = lines(card([sub("a", "error", 1), sub("b", "stopped", 2), sub("c", "running", 3)], { ended: true }));
assert.equal(bad.cats, "a:error@28,42 b:stopped@28,86 c:stopped@28,130 :main@12,14");
assert.ok(bad.svg.match(/ag-rim/g).length === 2 && !bad.svg.includes("ag-back"));
const resting = (g) => g.svg.slice(g.svg.indexOf('class="ag-cat is-main"')).includes('class="ag-lids"');
assert.deepEqual([resting(wait), resting(both), resting(bad)], [false, true, false], "the main cat rests only when every sub-agent got home");
assert.equal(resting(lines(card([sub("a", "done", 1)], { mainAwake: true }))), false, "the main agent's own turn is still open");
// Those running folded: the main agent's line goes down to their row, which goes on from there by itself.
assert.equal(lines(card(abc.map((id, i) => sub(id, "running", i + 1)))).stems[0], "main M12 14V204");
assert.match(T.graphHTML(card(abc.map((id, i) => sub(id, "running", i + 1)))).html, /<li class="ag-fold is-live"><svg aria-hidden="true"><path class="ag-line" d="M12 0V6"\/><path class="ag-line is-running" d="M12 6V6a8 8 0 0 0 8 8H28"\/>/);

// An answer that came since my last message leaves a fish till I open it; one folded away, before how many are.
{
  kept.clear();
  const fish = (c) => { const h = T.graphHTML(c).html; return [[...h.matchAll(/ is-fresh" data-sub="(\w+)"[^]*?<svg class="ag-fish"/g)].map((m) => m[1]).join(), /data-fold="over"[^]*?<\/button>/.exec(h)?.[0].includes("ag-fish")]; };
  const c = card([sub("a", "done", 5, { answer: "x" }), sub("b", "done", 9, { answer: "y" }), sub("c", "done", 9), sub("d", "running", 9)]);
  assert.deepEqual(fish(c), ["a,b", undefined], "none for one that answered nothing, or runs");
  c.ov.turns = [{ started_at: 1 }, { started_at: 6 }];
  assert.deepEqual(fish(c), ["b", undefined]);
  assert.deepEqual([T.readSub(c.ov.subagents[1]), T.readSub(c.ov.subagents[1]), T.readSub(c.ov.subagents[3])], [true, false, false]);
  assert.deepEqual(fish(c), ["", undefined]);
  c.ov.subagents[1] = sub("b", "done", 12, { answer: "y" });
  assert.deepEqual(fish(c), ["", undefined], "when it ended told anew: the same answer");
  c.ov.subagents[1] = sub("b", "done", 12, { answer: "z" });
  assert.deepEqual(fish(c), ["b", undefined], "resumed and done again: another answer");
  c.ended = true;
  assert.deepEqual(fish(c), ["", false]);
  const many = card(abc.map((id, i) => sub(id, "done", i + 1, { answer: id })));
  assert.deepEqual(fish(many), ["f", true]);
  for (const s of many.ov.subagents.slice(0, 5)) T.readSub(s);
  assert.deepEqual(fish(many), ["f", false]);
  for (let i = 0; i < 250; i++) T.readSub(sub("x" + i, "done", i));
  assert.equal(kept.get("subsRead").length, 200);
  for (const odd of [5, null, { a: 1 }]) {
    kept.set("subsRead", odd);
    assert.ok(fish(many)[0] === "f" && T.readSub(many.ov.subagents[5]) && fish(many)[0] === "", "whatever is kept there");
  }
  kept.clear();
}

// The rows: names and all else escaped, the answer whole in the tip.
const one = T.graphHTML(card([sub('a"<', "done", 1, { name: "<b>", answer: "**结论**\n<没有问题>" })])).html;
assert.match(one, /^<h3 class="sc-title"><span>子 agent<\/span><span>1<\/span><\/h3>/);
assert.ok(one.includes('data-sub="a&#34;&#60;" title="&#60;b&#62;\n完成 · general-purpose\n**结论**\n&#60;没有问题&#62;"') && !one.includes("<b>") && !one.includes('a"<'));

// What each says: what it is doing and since when, else what it answered or how it ended; a word just got, for a while.
const says = (c) => {
  const el = () => ({ textContent: "", dataset: {}, classList: { toggle(k, on) { this[k] = on; } } });
  const rows = ["", ...c.ov.subagents.map((s) => s.id)].map((id) => ({ dataset: { sub: id }, line: el(), time: id ? el() : null, querySelector(q) { return q === "time" ? this.time : this.line; } }));
  c.graph = { querySelectorAll: () => rows };
  T.writeGraph(c);
  return rows.map((r) => r.line.textContent + (r.line.classList["is-said"] ? "*" : "") + (r.time ? "|" + (r.time.dataset.since || "") + "|" + r.time.textContent : ""));
};
const talk = card([sub("a", "running", 5, { doing: { category: "read", what: "/w/update.sh" } }), sub("b", "done", 6, { answer: "**结论**\n可以合并" }), sub("c", "done", 6), sub("d", "error", 6)]);
assert.deepEqual(says(talk), ["1 个在忙", "正在读 update.sh|5|8s", "可以合并||03:25", "完成||03:25", "出错||03:25"]);
talk.subSays.set("a", "收到：先看回滚");
assert.equal(says(talk)[1], "收到：先看回滚*|5|8s");
talk.subSays.clear(); talk.ended = true;
assert.deepEqual(says(talk).slice(0, 2), ["都停下了", "||"], "its end unknown: nothing said of it");
assert.deepEqual([says(card([sub("a", "done", 1)]))[0], says(card([sub("a", "done", 1), sub("b", "done", 1)]))[0]], ["完成", "都做完了"]);

for (const [d, says] of [[null, "正在思考"], [{ category: "read", what: "/w/scripts/update.sh" }, "正在读 update.sh"], [{ category: "command", what: "跑测试" }, "跑测试"],
  [{ category: "search", what: "rollback" }, "正在搜索 rollback"], [{ category: "other", what: "x" }, "正在推进"], [{ category: "edit" }, "正在修改文件"]]) assert.equal(T.subDoing(d), says);

// What an answer says first: past a heading, unless that is all there is.
for (const [text, gist] of [["**结论**\n\n没有问题", "没有问题"], ["## Result\nAll good", "All good"], ["**Done** in time", "Done in time"], ["# Only this", "Only this"], ["", ""],
  ["**结论：**\n没有问题", "没有问题"], ["**未发现实质性回归，也未发现新增数据竞争。**\n\n细节如下", "未发现实质性回归，也未发现新增数据竞争。"], ["**Verdict: nothing blocks it**\nI compared", "Verdict: nothing blocks it"]]) assert.equal(T.subGist(text), gist);

// Messages: those there at the log's first read are old; then each once, the last few of a burst.
const mail = card([sub("a", "running", 1)]), ids = () => plain(T.subMail(mail).map((n) => n.id));
const at = Date.now(), note = (id, ago = 0) => ({ id, at: at - ago });
mail.ov.notes = [note("1")];
assert.deepEqual(ids(), []);
mail.ov.notes = [note("1"), note("2")];
assert.deepEqual([ids(), ids()], [["2"], []]);
mail.ov.notes = ["2", "3", "4", "5", "6"].map((id) => note(id));
assert.deepEqual(ids(), ["4", "5", "6"]);
mail.ov.notes = [note("0", 7200000), note("6"), note("7"), { id: "8" }];
assert.deepEqual(ids(), ["7"], "one from hours ago, come with a log read anew, is no news");

// One done since the last read hands its answer to its maker, once; one done before, long ago or with none does not.
const over = card([sub("a", "running", at), sub("b", "running", at, { parent: "a" }), sub("c", "running", at), sub("d", "done", at, { answer: "old" }), sub("e", "running", at - 7200000)]);
assert.deepEqual(plain(T.subMail(over)), []);
over.ov.subagents = over.ov.subagents.map((s) => (s.id === "a" ? s : { ...s, status: "done", ...(s.id !== "c" && { answer: "fine " + s.id }) }));
assert.deepEqual(plain(T.subMail(over)), [{ from: "b", to: "a", text: "fine b", at, done: true }]);
assert.deepEqual(plain(T.subMail(over)), []);
// One that had sent its answer as a message is not told twice.
const told = card([sub("a", "running", at)]);
T.subMail(told);
told.ov = { subagents: [sub("a", "done", at, { answer: "all fine" })], notes: [{ ...note("1"), from: "a", text: "all fine" }] };
assert.deepEqual(plain(T.subMail(told).map((n) => n.id)), ["1"]);
// One whose maker is not listed, drawn under the main agent, answers to it.
const lone = card([sub("a", "running", at, { parent: "gone" })]);
T.subMail(lone);
lone.ov.subagents = [sub("a", "done", at, { parent: "gone", answer: "fine" })];
assert.equal(T.subMail(lone)[0].to, "");

// Several at once: the latest three, oldest first, messages among them.
const burst = card(["d", "c", "b", "a"].map((id, i) => sub(id, "running", at)));
T.subMail(burst);
burst.ov.subagents = burst.ov.subagents.map((s, i) => ({ ...s, status: "done", answer: s.id, changed_at: at - i * 1000 }));
burst.ov.notes = [note("n", 500)];
assert.deepEqual(plain(T.subMail(burst).map((n) => n.id || n.text)), ["c", "n", "d"]);

// Drawn: the same as before is not drawn anew, whatever they do meanwhile; a fold keeps the list where it was, anything
// else keeps it to its end once there; the first ever to come is new too.
{
  const list = { scrollTop: 0, scrollHeight: 500, clientHeight: 100 }, box = { drawn: 0, hidden: true, parts: [], rows: [], mail: [], contains: (x) => !!x, getClientRects: () => [1],
    get innerHTML() { return this.html; }, set innerHTML(x) {
      this.html = x; this.drawn++; list.scrollTop = 0; this.mail = [];
      this.parts = [...x.matchAll(/<(?:path|g|button) [^>]*?class="([^"]*)"[^>]*? data-of="([^"]*)"/g)].map((m) => ({ dataset: { of: m[2] }, cls: m[1].split(" "), matches(q) { return q.split(", ").some((o) => o.split(".").slice(1).every((k) => this.cls.includes(k))); },
        style: { setProperty(k, v) { this[k] = v; } }, classList: { toggle(k, on) { this[k] = on; }, add(k) { this[k] = true; } } }));
      this.rows = [...x.matchAll(/data-sub="([^"]*)"/g)].map((m) => ({ dataset: { sub: m[1] }, line: { classList: { toggle() {} } }, time: { dataset: {} }, querySelector(q) { return q === "time" ? this.time : this.line; } }));
    },
    querySelector(q) { return !this.html ? null : q === ".sc-list" ? list : { append: (...x) => { this.mail.push(...x); } }; },
    querySelectorAll(q) { return q === "[data-sub]" ? this.rows : q === "[data-of]" ? this.parts : q === ".ag-cat" ? this.parts.filter((p) => p.cls.includes("ag-cat")) : q === ".ag-mail" ? this.mail
      : q === "button" ? this.rows.map((r) => ({ dataset: r.dataset, focus() { box.focused = r.dataset.sub; } })) : []; } };
  const moves = (k) => box.parts.filter((p) => p.classList[k] && (k === "is-new" || !p.cls.includes("ag-line"))).map((p) => p.dataset.of + ":" + p.cls.find((c) => /^ag-(off|back|cat|row)$/.test(c)) + (k === "is-moved" ? p.style["--dx"] : "")).join(), fresh = () => moves("is-new"), said = (id) => box.rows.find((r) => r.dataset.sub === id).line.textContent;
  // Drawn before the log is read, or found: what it turns out to have is old.
  for (const before of [null, { turns: [] }]) {
    const past = card([], { graph: box, root: {}, ov: before });
    T.drawGraph(past);
    past.ov = { v: "1", subagents: [sub("a", "running", at)], notes: [note("1")] };
    T.drawGraph(past);
    assert.ok(fresh() === "" && !later.length);
  }
  box.innerHTML = ""; box.drawn = 0;
  const live = card([], { graph: box, root: {}, ov: { v: "1", turns: [], subagents: [] } });
  T.drawGraph(live);
  assert.ok(box.hidden && fresh() === "");
  live.ov = { subagents: [sub("a", "running", at)], notes: [] };
  T.drawGraph(live);
  assert.ok(!box.hidden && fresh() === "a:ag-off,a:ag-cat,a:ag-row" && moves("is-moved") === "" && list.scrollTop === 500, "made since: it branches off");
  const n = box.drawn;
  live.ov = { subagents: [sub("a", "running", at, { doing: { category: "read", what: "b.go" } })], notes: [] };
  T.drawGraph(live);
  assert.ok(box.drawn === n && said("a") === "正在读 b.go", "only the words anew");
  list.scrollTop = 150;
  live.ov = { subagents: [sub("a", "done", at, { answer: "fine" })], notes: [] };
  T.drawGraph(live);
  assert.ok(box.drawn === n + 1 && fresh() === "a:ag-back" && moves("is-moved") === "a:ag-cat16px,a:ag-row16px" && list.scrollTop === 150, "back on the line; scrolled up, it stays there");
  // Its answer is on its way: told here, and to no other chat's.
  assert.equal(later.length, 1);
  later.shift()();
  assert.equal(said(""), "Sub a：fine");
  assert.ok(box.parts.find((p) => p.cls.includes("is-main")).classList["is-fed"], "the one that got it");
  later.shift()();
  assert.equal(said(""), "完成");
  const old = live.subSays;
  T.sendSubNote(live, { from: "a", to: "", text: "late" }, old);
  assert.equal(said(""), "Sub a：late");
  calm = false; // a fish; a tin for one whose text is sealed. Its size is no part of where it is (the scale property would be)
  T.sendSubNote(live, { from: "a", to: "", text: "" }, old);
  assert.ok(sent.html.includes("ag-tin") && sent.way.offsetRotate === "0deg");
  T.sendSubNote(live, { from: "a", to: "", text: "on its way" }, old); // as I leave for another chat: told in neither
  assert.ok(!sent.html.includes("ag-tin") && sent.way.offsetRotate === "auto" && /^path\("M0\.0 [\d.]+L/.test(sent.way.offsetPath));
  assert.deepEqual(plain(sent.frames.map((f) => [f.offsetDistance, f.transform, "scale" in f])), [["0%", "scale(0.3)", false], ["14%", "scale(1)", false], ["88%", "scale(1)", false], ["100%", "scale(0.3)", false]]);
  T.forgetGraph(live);
  arrive();
  assert.ok(live.subSays.size === 0 && old.get("") === "Sub a：late");
  calm = true;
  T.sendSubNote(live, { from: "a", to: "", text: "later" }, old);
  assert.ok(live.subSays.size === 0 && old.get("") === "Sub a：late");
  T.drawGraph(live);
  assert.ok(said("") === "完成" && fresh() === "", "another log: what it has is old");
  list.scrollTop = 400;
  live.ov.subagents = abc.map((id, i) => sub(id, "running", i));
  T.drawGraph(live);
  assert.equal(list.scrollTop, 500);
  list.scrollTop = 400; live.open.live = true;
  T.drawGraph(live, true);
  assert.equal(list.scrollTop, 400);
  // Drawn anew, the row I am on keeps the focus, and a fish on its way goes on.
  page.activeElement = { dataset: { sub: "b" } }; calm = false; box.mail = [];
  T.sendSubNote(live, { from: "a", to: "", text: "x" }, live.subSays);
  live.ov.subagents = live.ov.subagents.slice(0, 3);
  T.drawGraph(live);
  assert.deepEqual([box.focused, box.mail.length], ["b", 1]);
  // One that fails shivers; one done while its process is open beside the chat is read.
  live.ov.subagents = [sub("a", "error", at), sub("b", "running", at), sub("c", "running", at)];
  T.drawGraph(live);
  assert.equal(fresh(), "a:ag-cat");
  ctx.sessSubOpen = (c) => c === live && { id: "b" };
  live.ov.subagents = [sub("a", "error", at), sub("b", "done", at, { answer: "x" }), sub("c", "done", at, { answer: "y" })];
  T.drawGraph(live);
  assert.ok(kept.get("subsRead").length === 1 && kept.get("subsRead")[0].startsWith("b:"));
  // One done waits for what it made, then both walk back; folding moves none.
  live.ov.subagents = [sub("a", "done", at), sub("k", "running", at, { parent: "a" })];
  T.drawGraph(live);
  live.ov.subagents = [sub("a", "done", at), sub("k", "done", at, { parent: "a" })];
  T.drawGraph(live);
  assert.equal(moves("is-moved"), "a:ag-cat16px,k:ag-cat16px,a:ag-row16px,k:ag-row16px");
  live.ov.subagents = [...live.ov.subagents, sub("n", "running", at)];
  T.drawGraph(live);
  assert.ok(moves("is-moved") === "" && fresh() === "n:ag-off,n:ag-cat,n:ag-row", "those back already stay as they are");
  live.ov.subagents = [sub("a", "running", at), sub("k", "done", at, { parent: "a" })];
  T.drawGraph(live, true);
  assert.equal(moves("is-moved"), "");
  // Nor does anything while I am not there to see it.
  page.hidden = true; later.length = 0;
  live.ov.subagents = [sub("a", "done", at, { answer: "x" }), sub("k", "done", at, { parent: "a" }), sub("n", "running", at)];
  T.drawGraph(live);
  assert.ok(moves("is-moved") === "" && fresh() === "" && !later.length);
  page.hidden = false;
  // What started a motion is taken off once it ends: it does not start again as the rail comes back.
  const on = {}, gone = [];
  T.mountGraph({ rail: { querySelector: () => ({ addEventListener: (k, fn) => { on[k] = fn; } }) } });
  const ends = (animationName) => on.animationend({ animationName, target: { closest: (q) => q === ".is-new, .is-moved, .is-fed" && { classList: { remove: (...k) => gone.push(...k) } } } });
  ends("ag-say");
  assert.deepEqual(gone, [], "a word that came in meanwhile");
  ends("ag-slide");
  assert.deepEqual(gone, ["is-new", "is-moved", "is-fed"]);
}

for (const k of new Set(src.match(/"subs\.\w+"/g))) assert.equal(i18n.split(k + ":").length - 1, 2, k + " in zh and en");
`
	if out, err := runNodeScript(t, ".", script, tmpJS); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
