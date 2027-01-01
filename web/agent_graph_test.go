package web

import (
	"os"
	"path/filepath"
	"testing"
)

// The sub-agents beside a personal chat (12i): who has a row and who a seat on the card's edge, what is said of each, how
// the cats move, and which messages between them are new.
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
let calm = true; // reduced motion
const kept = new Map(); // what this browser keeps
// As much of an element as the cats and what flies over them need: made holds the animations run on it and its parts.
class El {
  constructor() { Object.assign(this, { dataset: {}, parts: {}, made: [], kids: [], vars: {} }); const has = this.has = new Set(), el = this;
    this.style = { setProperty(k, v) { el.vars[k] = v; } };
    this.classList = { add: (...k) => k.forEach((x) => has.add(x)), remove: (...k) => k.forEach((x) => has.delete(x)), toggle: (k, on) => (on ? has.add(k) : has.delete(k)), replace: (a, b) => { has.delete(a); has.add(b); } }; }
  querySelector(q) { return this.parts[q] ||= new El(); }
  get lastChild() { return this.querySelector("last"); }
  animate(frames, time) { const a = { frames, time }; this.made.push(a); return { finished: { then(ok) { a.arrive = ok; } } }; }
  insertBefore(el, next) { el.up = this; this.kids.splice(next ? this.kids.indexOf(next) : this.kids.length, 0, el); }
  append(el) { this.insertBefore(el); }
  remove() { this.up.kids.splice(this.up.kids.indexOf(this), 1); }
  getBoundingClientRect() {}
  get innerHTML() { return this.html; }
  set innerHTML(x) { this.html = x; this.kids = []; }
}
const page = { hidden: false, activeElement: null, createElementNS: () => new El() };
const ctx = vm.createContext({
  tx: (k, fb, v) => fb.replace(/\{(\w+)\}/g, (_, n) => v[n]), tlFormatDurMs: () => "8s", setText: (e, x) => { e.textContent = x; },
  firstCleanThreadLine: (x) => x.split("\n")[0].replace(/[*#]/g, "").trim(),
  esc: (x) => String(x ?? "").replace(/[&<>"]/g, (c) => "&#" + c.charCodeAt(0) + ";"), formatCalendarTimeCompact: () => "03:25", sessEnded: (c) => !!c.ended,
  document: page, store: { get: (k, d) => kept.get(k) ?? d, set: (k, v) => kept.set(k, v) }, sessSubOpen: () => null,
  prefersReducedMotion: () => calm, setTimeout: (fn, ms, ...a) => { later.push(() => fn(...a)); },
});
vm.runInContext(fs.readFileSync("js/12i-agent-graph.js", "utf8") + ["sessStandsOut", "sessSubStatus", "tlPhasePhrase", "hashField", "computeDualTextHash", "fnv1aFold", "djb2Fold"].map(extractFn).join("\n")
  + ";globalThis.T = { mountGraph, forgetGraph, graphRows, graphSeats, graphHTML, drawGraph, readSub, sendSubNote, writeGraph, subDoing, subMail, subGist };", ctx);
const T = ctx.T, plain = (x) => JSON.parse(JSON.stringify(x));
const sub = (id, status, at, more = {}) => ({ id, name: "Sub " + id, type: "general-purpose", status, started_at: at, changed_at: at, ...more });
const card = (subagents, more = {}) => { const c = { ov: { subagents, turns: [{ started_at: 0 }] }, open: {}, ...more }; T.forgetGraph(c); return c; };
const who = (c) => { const g = T.graphRows(c); return [g.rows.map((s) => s.id).join(" "), g.hid.live, g.hid.over]; };

// In the order they came, whatever the hub's, how each stands or when it ended.
const c = card([sub("c", "running", 3), sub("a", "running", 1), sub("d", "done", 4, { changed_at: 9 }), sub("b", "running", 2), sub("e", "done", 2, { changed_at: 8 })]);
assert.deepEqual(who(c), ["a b e c d", 0, 0]);
// One a sub-agent made comes after its maker, theirs after it in turn.
const kids = card([sub("a", "running", 1), sub("m", "running", 2), sub("n", "running", 6), sub("k", "running", 3, { parent: "m" }), sub("g", "running", 4, { parent: "k" }), sub("o", "done", 5, { parent: "g" })]);
assert.deepEqual(who(kids), ["a m k g o n", 0, 0]);
assert.deepEqual(who(card([sub("o", "running", 5, { parent: "gone" })])), ["o", 0, 0], "its maker not listed");
assert.equal(who(card([sub("x", "running", 1, { parent: "y" }), sub("y", "running", 2, { parent: "x" })]))[0], "", "a loop is never told of; it ends");

// Many running: the first ones, till unfolded; the row for one more takes what that one would.
const abc = ["a", "b", "c", "d", "e", "f"], many = card(abc.map((id, i) => sub(id, "running", i + 1)));
assert.deepEqual(who(many), ["a b c d", 2, 0]);
assert.match(T.graphHTML(many), /data-fold="live" aria-expanded="false"[^]*?>还有 2 个在忙<span/);
many.open.live = true;
assert.deepEqual(who(many), ["a b c d e f", 0, 0]);
assert.match(T.graphHTML(many), /data-fold="live" aria-expanded="true"[^]*?>收起<\/span>/);
many.ov.subagents.pop(); many.open = {};
assert.deepEqual(who(many), ["a b c d e", 0, 0]);
assert.ok(!T.graphHTML(many).includes("data-fold"));

// Many over: the latest, whoever still runs, and those that failed since my last message. One whose maker is folded
// comes after the next one up that shows.
const old = card([...abc.map((id, i) => sub(id, "done", i + 1)), sub("r", "running", 9, { parent: "a" })]);
assert.deepEqual(who(old), ["f r", 0, 5]);
assert.match(T.graphHTML(old), /data-fold="over" aria-expanded="false"[^]*?>更早的 5 个已结束<span/);
old.open.over = true;
assert.deepEqual(who(old), ["a r b c d e f", 0, 0]);
assert.match(T.graphHTML(old), /data-fold="over" aria-expanded="true"[^]*?>收起已结束的<\/span>/);
old.open = {};
old.ov.subagents[1].status = "error"; old.ov.subagents[2].status = "stopped";
assert.deepEqual(who(old), ["b f r", 0, 4]);
old.ov.turns = [{ started_at: 5 }];
assert.deepEqual(who(old), ["f r", 0, 5], "a failure from before my last message");
assert.deepEqual(who(card(["a", "b", "c", "d"].map((id, i) => sub(id, i < 2 ? "error" : "done", i + 1)))), ["a b c d", 0, 0], "a row for one takes what that one would");
// On a log that has ended none is said to run.
const past = card([sub("a", "running", 1), sub("b", "done", 2)], { ended: true });
assert.deepEqual(who(past), ["a b", 0, 0]);
assert.ok(!T.graphHTML(past).includes("is-running") && T.graphHTML(past).includes('is-sub is-over" data-sub="a"'));

// On the card's edge: the main agent's, then those at work, what one made close beside it and smaller; those done at the
// right, the first to come outermost.
const seats = (c) => [...T.graphSeats(c)].map(([id, at]) => id + "@" + at.x + (at.k < 1 ? "small" : "")).join(" ");
assert.equal(seats(card([sub("a", "running", 1)])), "@28 a@60");
assert.equal(seats(kids), "@28 a@60 m@92 k@113small g@134small n@166 o@228small");
assert.equal(seats(card([sub("a", "done", 1), sub("k", "running", 2, { parent: "a" }), sub("b", "done", 3)])), "@28 k@60small a@228 b@198");
// One that failed since my last message stays with those at work; from before it, or stopped, it is with the rest. On a
// log that has ended all are.
const bad = card([sub("a", "error", 1), sub("b", "stopped", 2), sub("c", "running", 3)]);
assert.equal(seats(bad), "@28 a@60 c@92 b@228");
bad.ov.turns = [{ started_at: 2 }];
assert.equal(seats(bad), "@28 c@60 a@228 b@198");
bad.ended = true;
assert.equal(seats(bad), "@28 a@228 b@198 c@168");
// Short of seats, those at work have them before any that failed, and the last to end before the first to come.
const twelve = [...Array(12).keys()].map((i) => sub("e" + i, "error", i + 1));
assert.match(seats(card([...twelve, sub("x", "running", 20), sub("y", "running", 21)])), /^@28 e0@\S+ .*e9@\S+ x@\S+ y@\S+$/);
assert.match(seats(card([sub("a", "done", 1, { changed_at: 99 }), ...abc.slice(1).map((id, i) => sub(id, "done", i + 2)), ...twelve.slice(4).map((s) => ({ ...s, status: "running" }))])), / a@228 d@216 e@204 f@192$/);
// However many: all on the edge, those at work in order and none on another, and the latest of those asleep beside them.
for (const [run, over] of [[1, 9], [8, 30], [12, 0], [40, 1], [40, 40], [0, 90], [3, 3]]) {
  const subs = [...Array(run + over).keys()].map((i) => sub("s" + i, i < run ? "running" : "done", i + 1)), at = T.graphSeats(card(subs));
  const x = (from, to) => subs.slice(from, to).filter((s) => at.has(s.id)).map((s) => at.get(s.id).x), up = x(0, run), down = x(run).reverse(), line = [28, ...up, ...down], note = run + " at work, " + over + " over";
  assert.equal(up.length, Math.min(run, 12), note);
  assert.ok(down.length >= Math.min(over, 1) && (!over || at.has(subs.at(-1).id)) && line.at(-1) <= 228, note);
  assert.ok(line.every((v, i) => !i || v - line[i - 1] >= (i <= up.length ? 11 : 11.9)), note + ": " + line);
}

// An answer that came since my last message leaves a fish till I open it; one folded away, before how many are.
{
  kept.clear();
  const fish = (c) => { const h = T.graphHTML(c); return [[...h.matchAll(/ is-fresh" data-sub="(\w+)"[^]*?<svg class="ag-fish"/g)].map((m) => m[1]).join(), /data-fold="over"[^]*?<\/button>/.exec(h)?.[0].includes("ag-fish")]; };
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

// The rows: names and all else escaped, the answer whole in the tip, and who made it.
const one = T.graphHTML(card([sub('a"<', "done", 1, { name: "<b>", answer: "**结论**\n<没有问题>" }), sub("k", "done", 2, { parent: 'a"<' })]));
assert.match(one, /^<h3 class="sc-title" data-sub=""><span>子 agent<\/span><span>2<\/span><span class="ag-says"><\/span><\/h3>/);
assert.ok(one.includes('data-sub="a&#34;&#60;" title="&#60;b&#62;\n完成 · general-purpose\n**结论**\n&#60;没有问题&#62;"') && !one.includes("<b>") && !one.includes('a"<'));
assert.ok(one.includes('title="Sub k\n完成 · general-purpose · &#60;b&#62; 派出"'));

// What each says: what it is doing and since when, else what it answered or how it ended; a word just got, for a while.
const says = (c) => {
  const el = () => ({ textContent: "", dataset: {}, classList: { toggle(k, on) { this[k] = on; } } });
  const rows = ["", ...c.ov.subagents.map((s) => s.id)].map((id) => ({ dataset: { sub: id }, line: el(), time: id ? el() : null, querySelector(q) { return q === "time" ? this.time : this.line; } }));
  c.subRows = { querySelectorAll: () => rows };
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

// Drawn: the rows the same as before are not drawn anew, whatever they do meanwhile; a fold keeps the list where it was,
// anything else keeps it to its end once there. The cats stay the same ones all along.
{
  const list = { scrollTop: 0, scrollHeight: 500, clientHeight: 100 }, box = { hidden: true, getClientRects: () => [1] };
  const body = { drawn: 0, rows: [], contains: (x) => !!x, get innerHTML() { return this.html; }, set innerHTML(x) {
      this.html = x; this.drawn++; list.scrollTop = 0;
      this.rows = [...x.matchAll(/data-sub="([^"]*)"/g)].map((m) => ({ dataset: { sub: m[1] }, line: { classList: { toggle() {} } }, time: { dataset: {} }, querySelector(q) { return q === "time" ? this.time : this.line; } }));
    },
    querySelector() { return this.html ? list : null; },
    querySelectorAll(q) { return q === "button" ? this.rows.map((r) => ({ dataset: r.dataset, focus() { body.focused = r.dataset.sub; } })) : this.rows; } };
  const drawn = (ov) => card([], { graph: box, subRows: body, sill: new El(), root: {}, ov }), said = (id) => body.rows.find((r) => r.dataset.sub === id).line.textContent;
  // Each cat, in the order they lie over each other, with what it is up to.
  const cats = (c) => c.sill.kids.filter((x) => x.has.has("ag-cat")).map((x) => (x.dataset.sub || "main") + ["new", "walk", "hurt", "fed", "last", "resting"].filter((k) => x.has.has("is-" + k)).map((k) => "+" + k).join("")).join(" ");
  const el = (c, id) => c.cats.get(id).el, still = (c) => { for (const x of c.sill.kids) x.classList.remove("is-new", "is-walk", "is-hurt", "is-fed"); };
  // Drawn before the log is read, or found: what it turns out to have is old.
  for (const before of [null, { turns: [] }]) {
    const past = drawn(before);
    T.drawGraph(past);
    past.ov = { v: "1", subagents: [sub("a", "running", at)], notes: [note("1")] };
    T.drawGraph(past);
    assert.ok(cats(past) === "main a" && !later.length);
  }
  body.innerHTML = ""; body.drawn = 0;
  const live = drawn({ v: "1", turns: [], subagents: [] });
  T.drawGraph(live);
  assert.ok(box.hidden && cats(live) === "");
  live.ov = { subagents: [sub("a", "running", at)], notes: [] };
  T.drawGraph(live);
  assert.ok(!box.hidden && cats(live) === "main a+new" && list.scrollTop === 500, "made since: it rises");
  assert.deepEqual([el(live, "a").style.transform, el(live, "a").querySelector("title").textContent], ["translate(60px, 40px) scale(1.1)", "Sub a"]);
  still(live);
  const n = body.drawn, a = el(live, "a");
  live.ov = { subagents: [sub("a", "running", at, { doing: { category: "read", what: "b.go" } })], notes: [] };
  T.drawGraph(live);
  assert.ok(body.drawn === n && said("a") === "正在读 b.go" && cats(live) === "main a", "only the words anew");
  list.scrollTop = 150;
  live.ov = { subagents: [sub("a", "done", at, { answer: "fine" })], notes: [] };
  T.drawGraph(live);
  assert.ok(body.drawn === n + 1 && el(live, "a") === a && cats(live) === "main+resting a+walk+last" && list.scrollTop === 150, "it walks over; scrolled up, the list stays there");
  assert.ok(a.has.has("is-done") && !a.has.has("is-running") && a.style.transform.startsWith("translate(228px"));
  assert.deepEqual(a.vars, { "--d": a.vars["--d"], "--w": "0.4s", "--t": "1.8s", "--n": 7 }, "once its answer is off");
  // Its answer is on its way: told here, and to no other chat's.
  assert.equal(later.length, 1);
  later.shift()();
  assert.equal(said(""), "Sub a：fine");
  assert.ok(cats(live).startsWith("main+fed"), "the one that got it");
  later.shift()();
  assert.equal(said(""), "完成");
  const old = live.subSays, sent = (c) => { const g = c.sill.kids.at(-1); return { html: g.innerHTML, mail: g.lastChild, ...g.lastChild.made[0] }; };
  T.sendSubNote(live, { from: "a", to: "", text: "late" }, old);
  assert.equal(said(""), "Sub a：late");
  calm = false; // a fish from where it sat; a tin along the edge for one whose text is sealed. Its size is no part of where it is (the scale property would be)
  T.sendSubNote(live, { from: "a", to: "", text: "" }, old);
  assert.ok(sent(live).html.includes("ag-tin") && sent(live).mail.style.offsetRotate === "0deg" && sent(live).mail.style.offsetPath === 'path("M228 35H28")');
  T.sendSubNote(live, { from: "a", to: "", text: "on its way", x: 60 }, old); // as I leave for another chat: told in neither
  const fish = sent(live);
  assert.ok(!fish.html.includes("ag-tin") && fish.mail.style.offsetRotate === "auto" && /^path\("M60 12\.[45]\d*Q44 /.test(fish.mail.style.offsetPath));
  assert.deepEqual(plain(fish.frames.map((f) => [f.offsetDistance, f.transform, "scale" in f])), [["0%", "scale(0.3)", false], ["14%", "scale(1)", false], ["86%", "scale(1)", false], ["100%", "scale(0.3)", false]]);
  T.forgetGraph(live);
  fish.arrive();
  assert.ok(live.subSays.size === 0 && old.get("") === "Sub a：late");
  calm = true;
  T.sendSubNote(live, { from: "a", to: "", text: "later" }, old);
  assert.ok(live.subSays.size === 0 && old.get("") === "Sub a：late");
  T.drawGraph(live);
  assert.ok(said("") === "完成" && cats(live) === "main+resting a+last", "another log: what it has is old");
  live.mainAwake = true;
  T.drawGraph(live);
  assert.equal(cats(live), "main a+last", "the main agent's own turn is still open");
  live.mainAwake = false;
  list.scrollTop = 400;
  live.ov.subagents = abc.map((id, i) => sub(id, "running", i + 1));
  T.drawGraph(live);
  assert.equal(list.scrollTop, 500);
  list.scrollTop = 400; live.open.live = true;
  T.drawGraph(live, true);
  assert.equal(list.scrollTop, 400);
  // Drawn anew, the row I am on keeps the focus, and a tin on its way goes on: those at work look after it, those it
  // passes hop, and one whose cat is gone has its seat taken.
  page.activeElement = { dataset: { sub: "b" } }; calm = false; still(live);
  T.sendSubNote(live, { from: "a", to: "d", text: "" }, live.subSays);
  assert.deepEqual(["", ...abc].map((id) => [".ag-look", ".ag-hop"].map((q) => el(live, id).querySelector(q).made.length).join("")).join(" "), "10 10 11 11 10 10 10");
  live.ov.subagents = live.ov.subagents.slice(0, 3);
  T.drawGraph(live);
  assert.deepEqual([body.focused, cats(live), live.sill.kids.length], ["b", "main a b c", 5]);
  sent(live).arrive();
  assert.equal(live.sill.kids.length, 4);
  // One that fails shivers; one done while its process is open beside the chat is read.
  live.ov.subagents = [sub("a", "error", at), sub("b", "running", at), sub("c", "running", at)];
  T.drawGraph(live);
  assert.equal(cats(live), "main a+hurt b c");
  still(live);
  ctx.sessSubOpen = (c) => c === live && { id: "b" };
  live.ov.subagents = [sub("a", "error", at), sub("b", "done", at, { answer: "x" }), sub("c", "running", at)];
  T.drawGraph(live);
  assert.ok(kept.get("subsRead").length === 1 && kept.get("subsRead")[0].startsWith("b:"));
  assert.deepEqual([cats(live), el(live, "c").vars["--w"]], ["main a b+walk+last c+walk", "0.4s"], "the next one takes its seat only once it sets off");
  still(live);
  // Done as well, the one already asleep slides over; one made meanwhile lies where it belongs.
  live.ov.subagents = [sub("0", "running", at - 1), sub("a", "done", at), sub("b", "done", at, { answer: "x" }), sub("c", "running", at)];
  T.drawGraph(live);
  assert.equal(cats(live), "main 0+new a+walk+last b c");
  assert.equal(el(live, "b").style.transform, "translate(198px, 40px) scale(1.1)");
  // Sent to another seat on its way, it goes on from where it is at once, while those still seated wait.
  const RealDate = vm.runInContext("Date", ctx), busy = drawn({ v: "1", turns: [], subagents: [] });
  let now = at;
  ctx.Date = { now: () => now };
  for (const st of [["running", "running", "running", "running"], ["done", "running", "running", "running"], ["done", "done", "running", "running"]]) {
    busy.ov = { subagents: st.map((x, i) => sub(abc[i], x, at, i === 1 && x === "done" ? { answer: "x" } : {})), notes: [] };
    T.drawGraph(busy);
    now += 200;
  }
  assert.deepEqual([busy.cats.get("c").from, el(busy, "c").vars["--w"], el(busy, "c").vars["--t"]], [108, "0s", "0.6s"], "halfway from 124 to 92, now on to 60");
  assert.equal(el(busy, "b").vars["--w"], "0s", "on its way too");
  now += 5000;
  busy.ov = { subagents: busy.ov.subagents.map((s) => (s.id === "c" ? { ...s, status: "done", answer: "y", changed_at: now } : s)), notes: [] };
  T.drawGraph(busy);
  assert.deepEqual([busy.cats.get("d").from, el(busy, "d").vars["--w"]], [92, "0.4s"]);
  now += 600; later.length = 0;
  busy.ov = { subagents: busy.ov.subagents.map((s) => (s.id === "d" ? { ...s, status: "done", answer: "z", changed_at: now } : s)), notes: [] };
  T.drawGraph(busy);
  later.shift()();
  assert.ok(sent(busy).mail.style.offsetPath.startsWith('path("M76 '), "done on its way, it sends its answer from there");
  // One asleep slides over, and on, without a step.
  const quiet = drawn({ v: "1", turns: [], subagents: [] });
  for (const [x, y] of [["running", "running"], ["running", "done"], ["done", "done"]]) {
    quiet.ov = { subagents: [sub("x", x, at - 2), sub("y", y, at - 1), sub("a", "done", at)], notes: [] };
    T.drawGraph(quiet);
    now += 200;
  }
  assert.deepEqual([quiet.cats.get("a").x, quiet.cats.get("a").from, el(quiet, "a").has.has("is-walk"), el(quiet, "x").has.has("is-walk")], [168, 212, false, true]);
  ctx.Date = RealDate;
  // Nothing moves while I am not there to see it.
  page.hidden = true; later.length = 0; still(live);
  live.ov.subagents = [sub("a", "done", at, { answer: "x" }), sub("c", "error", at), sub("n", "running", at)];
  T.drawGraph(live);
  assert.ok(cats(live) === "main a+last c n" && el(live, "c").vars["--t"] === "0s" && !later.length);
  page.hidden = false;
  // What started a motion is taken off once that one ends: it does not start again as the rail comes back.
  const on = {}, rail = { shown: [1], getClientRects() { return this.shown; }, querySelector: () => new El(), addEventListener: (k, fn) => { on[k] = fn; } };
  const opened = [], g = { rail: { querySelector: () => rail }, open: {} };
  ctx.openSessSub = (c, id) => opened.push(id);
  T.mountGraph(g);
  const ends = (animationName, how = "animationend") => { const gone = []; on[how]({ animationName, target: { closest: (q) => ({ classList: { remove: (k) => gone.push(q + "-" + k) } }) } }); return gone.join(); };
  assert.deepEqual(["ag-say", "ag-zed", "ag-step", "ag-twitch", "ag-rise", "ag-shiver"].map((k) => ends(k)), ["", "", ".is-walk-is-walk", ".is-fed-is-fed", ".is-new-is-new", ".is-hurt-is-hurt"]);
  const cut = () => ends("ag-step", "animationcancel");
  assert.deepEqual([cut(), (rail.shown = [], cut())], ["", ".is-walk-is-walk"], "steps counted anew go on; cut short as the rail goes, they are over");
  on.click({ target: { closest: () => ({ dataset: { sub: "a" } }) } }); // a row or its cat
  assert.deepEqual(opened, ["a"]);
}

for (const k of new Set(src.match(/"subs\.\w+"/g))) assert.equal(i18n.split(k + ":").length - 1, 2, k + " in zh and en");
`
	if out, err := runNodeScript(t, ".", script, tmpJS); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
