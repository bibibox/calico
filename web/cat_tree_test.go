package web

import (
	"os"
	"path/filepath"
	"testing"
)

// The cats beside a personal chat (12i): who has a shelf, who is asleep, what is said of each, and which messages
// between them are new. Drawing them is the browser's.
func TestCatTree(t *testing.T) {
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
const ctx = vm.createContext({
  tx: (k, fb, v) => fb.replace(/\{(\w+)\}/g, (_, n) => v[n]), curLang: () => "zh", document: { activeElement: null },
  esc: (x) => String(x ?? "").replace(/[&<>"]/g, (c) => "&#" + c.charCodeAt(0) + ";"), formatCalendarTimeCompact: () => "03:25", sessEnded: (c) => !!c.ended,
});
vm.runInContext(fs.readFileSync("js/12i-cat-tree.js", "utf8") + ["sessStandsOut", "sessSubStatus", "tlPhasePhrase"].map(extractFn).join("\n")
  + ";globalThis.T = { forgetCats, catPlaces, catTreeHTML, catDoing, catMail, catSVG };", ctx);
const T = ctx.T, plain = (x) => JSON.parse(JSON.stringify(x));
const cat = (id, status, at, more = {}) => ({ id, name: "Cat " + id, type: "general-purpose", status, started_at: at, changed_at: at, ...more });
const card = (subagents, more = {}) => { const c = { ov: { subagents, turns: [{ started_at: 0 }] }, ...more }; T.forgetCats(c); return c; };
const places = (c, open = false, room = 4) => { const p = T.catPlaces(c, open, room); return plain({ on: p.shelves.map((r) => r.s.id + ":" + r.at).join(" "), hid: p.hid.map((s) => s.id).join(), pad: p.pad.map((s) => s.id).join(), folds: p.folds }); };

// On the shelves in the order they came, whatever the hub's; those done on the pad, the latest first.
const c = card([cat("c", "running", 3), cat("a", "running", 1), cat("d", "done", 4, { changed_at: 9 }), cat("b", "running", 2), cat("e", "done", 5, { changed_at: 8 })]);
assert.deepEqual(places(c), { on: "a:l b:r c:l", hid: "", pad: "d,e", folds: false });
// One done, another come: those left keep their order and their coats.
const coats = [...c.cats];
c.ov.subagents = [cat("z", "running", 0), cat("c", "running", 3), cat("a", "done", 1, { changed_at: 10 }), cat("b", "running", 2)];
assert.equal(places(c).on, "b:l c:r z:l");
assert.deepEqual([...c.cats].slice(0, coats.length), coats);
// A sub-agent's own hang from its maker's shelf, at the right, however deep; one whose maker has none, has its own.
const kids = card([cat("a", "running", 1), cat("m", "running", 2), cat("k", "running", 3, { parent: "m" }), cat("g", "running", 4, { parent: "k" }), cat("o", "running", 5, { parent: "d" }), cat("d", "done", 0)]);
assert.equal(places(kids).on, "a:l m:r k:sub g:sub o:l");
assert.equal(places(card([cat("x", "running", 1, { parent: "y" }), cat("y", "running", 2, { parent: "x" })])).on, "", "a loop is never told of; it ends");
// Short of room the rest are behind the shelves till unfolded; one more takes what the row for it would.
const many = card(["a", "b", "c", "d", "e", "f"].map((id, i) => cat(id, "running", i + 1)));
assert.deepEqual(places(many), { on: "a:l b:r c:l d:r", hid: "e,f", pad: "", folds: true });
assert.deepEqual(places(many, true), { on: "a:l b:r c:l d:r e:l f:r", hid: "", pad: "", folds: true });
many.ov.subagents.pop();
assert.equal(places(many).on, "a:l b:r c:l d:r e:l");
// One failed or stopped keeps its shelf till my next message; on a log that has ended none has one.
const bad = card([cat("a", "error", 5), cat("b", "stopped", 5), cat("c", "running", 5)]);
assert.equal(places(bad).on, "a:l b:r c:l");
bad.ov.turns = [{ started_at: 6 }];
assert.deepEqual(places(bad), { on: "c:l", hid: "", pad: "a,b", folds: false });
bad.ended = true;
assert.equal(places(bad).on, "");

const html = (c, slept = false) => T.catTreeHTML(c, T.catPlaces(c, !!c.open?.more, 4), slept);
// The tree: the main agent on top, a pose a state, names escaped; no tree once all are asleep.
const one = html(card([cat("a<", "running", 1, { name: "<b>" })]));
assert.match(one, /class="ct-row ct-top is-running" data-cat="">[^]*?<h3>子 agent<span>1<\/span><\/h3>/);
assert.match(one, /<button type="button" class="ct-row at-l is-running" data-cat="a&#60;" title="&#60;b&#62;\n进行中 · general-purpose">/);
assert.ok(!one.includes("<b>") && /<div class="ct-row ct-base">/.test(one), "nothing on the pad: nothing to click there");
const asleep = card([cat("a", "done", 1), cat("b", "done", 2), cat("c", "done", 3), cat("d", "done", 4)]);
assert.ok(!html(asleep).includes("ct-post") && html(asleep).includes("4 个都做完了") && html(asleep).includes("最近：Cat d") && html(asleep).match(/data-heap/g).length === 3);
assert.ok(html(asleep, true).match(/ct-slept/g).length === 4 && html(asleep, true).includes("收起") && !html(asleep, true).includes("data-heap"));
asleep.ov.subagents[0].status = "error"; asleep.ov.turns = [{ started_at: 9 }];
assert.ok(html(asleep).includes("4 个已结束"), "not all of them done");
assert.match(html(card([cat("a", "done", 1), cat("b", "running", 2)])), /class="ct-row ct-base" data-cat="a"[^]*?Cat a/, "one alone on the pad, by its name");
// Behind the shelves: how many, and the way back once unfolded.
const six = card(["a", "b", "c", "d", "e", "f"].map((id, i) => cat(id, "running", i + 1)), { open: {} });
assert.match(html(six), /data-fold="more" aria-expanded="false">[^]*还有 2 个/);
six.open.more = true;
assert.match(html(six), /data-fold="more" aria-expanded="true"><span class="ct-text"><span class="ct-name">收起/);

for (const [d, says] of [[null, "正在思考"], [{ category: "read", what: "/w/scripts/update.sh" }, "正在读 update.sh"], [{ category: "command", what: "跑测试" }, "跑测试"],
  [{ category: "search", what: "rollback" }, "正在搜索 rollback"], [{ category: "other", what: "x" }, "正在推进"], [{ category: "edit" }, "正在修改文件"]]) assert.equal(T.catDoing(d), says);

// Messages: those there at the log's first read are old; then each once, the last few of a burst.
const mail = card([cat("a", "running", 1)]), ids = () => plain(T.catMail(mail).map((n) => n.id));
const at = Date.now(), note = (id, ago = 0) => ({ id, at: at - ago });
mail.ov.notes = [note("1")];
assert.deepEqual(ids(), []);
mail.ov.notes = [note("1"), note("2")];
assert.deepEqual([ids(), ids()], [["2"], []]);
mail.ov.notes = ["2", "3", "4", "5", "6"].map((id) => note(id));
assert.deepEqual(ids(), ["4", "5", "6"]);
mail.ov.notes = [note("0", 7200000), note("6"), note("7"), { id: "8" }];
assert.deepEqual(ids(), ["7"], "one from hours ago, come with a log read anew, is no news");

for (const k of new Set(src.match(/"cats\.\w+"/g))) assert.equal(i18n.split(k + ":").length - 1, 2, k + " in zh and en");
`
	if out, err := runNodeScript(t, ".", script, tmpJS); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
