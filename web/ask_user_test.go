package web

import (
	"io/fs"
	"regexp"
	"testing"
)

// The page's own confirm and prompt (00c-ask-user.js) in node on a stand-in <dialog>: one question on screen at a time,
// the rest in turn; ok is a yes (or the trimmed text), any other way out a no; leaving answers all of them; a message a
// question holds back can be read meanwhile; the page's shortcuts hear no key, and a held Enter answers nothing.
func TestAskUser(t *testing.T) {
	t.Parallel()
	b, err := rawFS.ReadFile("js/00c-ask-user.js")
	if err != nil {
		t.Fatal(err)
	}
	out, err := runNodeScript(t, "", `
const assert = require("node:assert/strict");
const esc = (s) => String(s).replace(/</g, "&lt;"), tx = (k, zh) => zh, shown = [], keys = new Set();
const addEventListener = (t, f, capture) => { assert.deepEqual([t, capture], ["keydown", true]); keys.add(f); };
const removeEventListener = (t, f) => keys.delete(f);
const document = { body: { append: (d) => shown.push(d) }, createElement: () => {
  const on = {}, input = { value: "" }, cancel = { addEventListener: (t, f) => (cancel.click = f) };
  return { open: false, returnValue: "", innerHTML: "", input, cancel, setAttribute() {}, addEventListener: (t, f) => (on[t] = f), showModal() { this.open = true; },
    remove() { shown.splice(shown.indexOf(this), 1); }, querySelector: (s) => (s === "input" ? input : cancel),
    close(v) { if (!this.open) return; this.open = false; if (v !== undefined) this.returnValue = v; setImmediate(() => on.close()); } }; // its event comes later, as in a browser
} };
const tick = () => new Promise((r) => setImmediate(() => setImmediate(r)));
`+string(b)+`
(async () => {
  const said = [], q = (title, more) => askUser({ icon: "close", title, ok: "移除", ...more }).then((a) => said.push([title, a]));
  q("a <b>", { danger: true, text: ["one", "two"] });
  q("b");
  assert.equal(shown.length, 1, "one at a time");
  assert.ok(shown[0].innerHTML.includes("a &lt;b>") && /<p>one<\/p><p>two<\/p>/.test(shown[0].innerHTML));
  assert.match(shown[0].innerHTML, /<button type="button" autofocus>取消/, "Enter on a red one says no");
  shown[0].cancel.click();
  await tick();
  assert.deepEqual([said, shown.length], [[["a <b>", false]], 1], "a no; the next one's turn");
  assert.match(shown[0].innerHTML, /value="ok" autofocus>移除/);
  shown[0].close("ok");
  await tick();
  assert.deepEqual([said.pop(), shown.length, keys.size], [["b", true], 0, 0]);

  q("name", { input: {} });
  shown[0].input.value = "  opus ";
  shown[0].close("ok");
  await tick();
  assert.deepEqual(said.pop(), ["name", "opus"]);
  q("name", { input: {} });
  shown[0].input.value = "opus";
  shown[0].close();
  await tick();
  assert.deepEqual(said.pop(), ["name", false], "typed, then left: no name");

  said.length = 0;
  q("send", { keep: "消息" });
  q("later");
  assert.equal(askedKeep(), "消息");
  dropAsks();
  await tick();
  assert.deepEqual([said.sort(), shown.length, askedKeep()], [[["later", false], ["send", false]], 0, ""], "leaving answers them all");
  dropAsks();

  q("key");
  let stopped = 0, prevented = 0;
  const press = (key, repeat = false) => { for (const f of keys) f({ key, repeat, stopImmediatePropagation: () => stopped++, preventDefault: () => prevented++ }); };
  press("Enter", true);
  assert.deepEqual([stopped, prevented], [1, 1]);
  press("Enter");
  press("Escape");
  assert.deepEqual([stopped, prevented], [3, 1], "the browser's own part in the dialog stays");
})().catch((e) => { console.error(e); process.exit(1); });
`)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// Every question the page asks is askUser's: the browser's dialogs freeze the page and look like nothing else on it.
func TestNoBrowserDialogs(t *testing.T) {
	t.Parallel()
	native := regexp.MustCompile("(?:^|[^\\w$.]|\\b(?:window|globalThis|self)\\.)(?:alert|confirm|prompt)\\((?:tx\\(|[\\[`\"']|\\w+\\))")
	files, err := fs.Glob(rawFS, "js/*.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range append(files, "quota.js", "share-card.js") {
		b, err := rawFS.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if m := native.Find(b); m != nil {
			t.Errorf("%s: %q: ask with askUser (js/00c-ask-user.js)", f, m)
		}
	}
}
