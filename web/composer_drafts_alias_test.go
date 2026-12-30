package web

import (
	"strings"
	"testing"
)

// bindComposer's drafts, the real code in node: a composer with no scope (a store of its own) gets a failed send
// back, and only that one; a draft parked under an ID the Hub merged into another conversation's comes back there as
// it was left (selection, editor state, files) over an empty one, in front of its text otherwise, and an empty one
// changes nothing; a send still out under the earlier ID keeps the merged conversation from sending again. A delivery
// comes back only when refused, to the scope it was written for, and one nobody can vouch for only on the user's word.
func TestComposerDraftsComeBack(t *testing.T) {
	t.Parallel()
	b, err := rawFS.ReadFile("js/20-input-menus-boot.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	cut := func(from, until string) string {
		i := strings.Index(src, from)
		j := strings.Index(src[max(i, 0):], until)
		if i < 0 || j < 0 {
			t.Fatalf("js: %q … %q not found", from, until)
		}
		return src[i : i+j]
	}
	script := composerDraftStubs + cut("  function trackIME(", "  // Newline edit") +
		cut("  function bindComposer(", "  // Composers edit in CodeMirror") + composerDraftChecks
	out, err := runNodeScriptOutput(t, "", script)
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("composer drafts: %v\n%s", err, out)
	}
}

const composerDraftStubs = `
const sidAliases = new Map(), canonSid = (k) => sidAliases.get(k) || k;
const mountFeed = () => {}, feedTyped = () => {}, playFeed = () => {};
const $ = () => null, grow = () => {}, seedUploadedThumbs = () => {}, tx = (k, s) => s, toasts = [], acts = [], toast = (m, k, o) => { toasts.push(m); acts.push(o?.action); };
const formatWithFiles = (fs, t) => t + "\n附件：" + fs.map((f) => f.path).join(",");
const assert = (ok, what) => { if (!ok) throw new Error(what); };
const mkForm = () => ({ on: {}, addEventListener(t, f) { this.on[t] = f; } });
const withFiles = (form) => Object.assign(form, { _files: [], _showFiles(l) { this._files = l; }, _restoreFiles(fs) { this._files.unshift(...fs); } });
const submit = (form) => form.on.submit({ preventDefault() {} });
const store = () => ({ map: new Map(), live: new Map() });
// A textarea; editor: one that parks, unparks and prepends with a state of its own, as composerEditor does.
function mkInput(editor) {
  const el = { value: "", selectionStart: 0, selectionEnd: 0, addEventListener() {}, setSelectionRange(a, b) { this.selectionStart = a; this.selectionEnd = b; } };
  return !editor ? el : Object.assign(el, {
    state: "",
    park() { return { text: this.value, start: this.selectionStart, end: this.selectionEnd, state: this.state }; },
    unpark(d) { this.value = d.text; this.setSelectionRange(d.start, d.end); this.state = d.state || "new"; },
    prependDraft(t, d) {
      if (d) { if (d.state) d.state += "<" + t; return; }
      this.value = t + this.value;
      this.setSelectionRange(this.selectionStart + t.length, this.selectionEnd + t.length);
      this.state += "<" + t;
    },
  });
}
`

const composerDraftChecks = `
(async () => {
  const f1 = mkForm(), i1 = mkInput(), f2 = mkForm(), i2 = mkInput();
  const c1 = bindComposer(f1, i1, async () => { throw new Error("失败"); }, null);
  bindComposer(f2, i2, async () => {}, null);
  i1.value = "你好";
  i2.value = "别处";
  await submit(f1);
  assert(i1.value === "你好" && i2.value === "别处" && !c1.isSending() && toasts.at(-1) === "失败", "an unscoped failed send comes back to its own box: " + i1.value);

  let s3 = "A";
  const f3 = withFiles(mkForm()), i3 = mkInput(true), st3 = store();
  const c3 = bindComposer(f3, i3, async () => {}, null, { drafts: st3, scope: () => s3 });
  Object.assign(i3, { value: "hello", selectionStart: 1, selectionEnd: 3, state: "SA" });
  f3._files = ["a.png"];
  s3 = "X"; c3.syncScope();
  sidAliases.set("A", "B");
  s3 = "B"; c3.syncScope();
  assert(i3.value === "hello" && i3.selectionStart === 1 && i3.selectionEnd === 3 && i3.state === "SA" && f3._files.join() === "a.png" && !st3.map.has("A"),
    "alone, the merged draft comes back as it was left: " + JSON.stringify(i3));

  let s4 = "C";
  const i4 = mkInput(true), st4 = store();
  const c4 = bindComposer(withFiles(mkForm()), i4, async () => {}, null, { drafts: st4, scope: () => s4 });
  i4.state = "SC";
  s4 = "D"; c4.syncScope();
  Object.assign(i4, { value: "hello", selectionStart: 5, selectionEnd: 5, state: "SD" });
  s4 = "E"; c4.syncScope();
  i4.state = "SE";
  sidAliases.set("C", "E");
  c4.syncScope();
  assert(i4.value === "" && i4.state === "SE" && !st4.map.has("C"), "an empty merged draft changes nothing: " + JSON.stringify(i4));
  Object.assign(i4, { value: "world", selectionStart: 2, selectionEnd: 2, state: "SE2" });
  sidAliases.set("D", "E");
  c4.syncScope();
  assert(i4.value === "hello\nworld" && i4.selectionStart === 8 && i4.selectionEnd === 8 && i4.state === "SE2<hello\n" && !st4.map.size,
    "text on both sides: both kept, the merged one in front: " + JSON.stringify(i4));

  let s5 = "F", release;
  const sent = [], f5 = mkForm(), i5 = mkInput();
  const c5 = bindComposer(f5, i5, (text) => { sent.push(text); return new Promise((ok) => { release = ok; }); }, null, { drafts: store(), scope: () => s5 });
  i5.value = "一次";
  const first = submit(f5);
  sidAliases.set("F", "G");
  s5 = "G"; c5.syncScope();
  i5.value = "又一次";
  await submit(f5);
  assert(c5.isSending() && sent.join() === "一次", "a send out under the earlier ID holds the merged conversation's: " + sent.join());
  assert(f5._hasParkedDraft(), "a message still on its way is unsent: a reload waits for it");
  release();
  await first;
  assert(!c5.isSending(), "the send done, it may send again");
  assert(!f5._hasParkedDraft(), "nothing left on its way");

  // A delivery's outcome (00b): refused, the message comes back as written, its very file along; nobody can tell, it
  // stays out (never a second message) until the user puts it back; one that went in stays sent; one settling later
  // (an early launch's first message) or naming its conversation (restoreKey) goes back there, never to the one shown.
  const revoked = [];
  const f6 = Object.assign(withFiles(mkForm()), { _takeFiles() { return this._files.splice(0); }, _revokeFiles(fs) { revoked.push(...fs); } }), i6 = mkInput(), st6 = store();
  const sent6 = [], fa = { name: "a.png", path: "/tmp/a.png" };
  let answer = null;
  bindComposer(f6, i6, (text) => { sent6.push(text); return answer(); }, null, { drafts: st6, scope: () => "S" });
  const send6 = async (text, a) => { i6.value = text; f6._files = [fa]; answer = a; await submit(f6); };
  const said = (delivery, x = {}) => async () => { throw Object.assign(new Error("没进去"), { delivery, ...x }); };
  const clean = () => { i6.value = ""; f6._files = []; };
  await send6("被拒", said("rejected"));
  assert(i6.value === "被拒" && f6._files.length === 1 && f6._files[0] === fa && sent6.at(-1) === "被拒\n附件：/tmp/a.png", "refused: back as written, file and all");
  clean();
  await send6("说不准", said("unknown"));
  assert(i6.value === "" && !f6._files.length && acts.at(-1)?.label === "放回草稿", "unknown: nothing comes back by itself");
  acts.at(-1).run();
  assert(i6.value === "说不准" && f6._files[0] === fa, "put back on the user's word");
  assert(!revoked.length, "put back: its file and preview kept");
  clean();
  await send6("写进去了", said("written"));
  assert(i6.value === "" && !f6._files.length && toasts.at(-1) === "没进去", "written: stays sent, its word told");
  let late;
  await send6("先起会话", async () => ({ later: new Promise((ok, no) => { late = no; }), key: "P" }));
  assert(i6.value === "", "accepted: the composer is free");
  late(Object.assign(new Error("启动失败"), { delivery: "rejected" }));
  await new Promise((r) => setImmediate(r));
  assert(st6.map.get("P")?.text === "先起会话" && st6.map.get("P").files[0] === fa && i6.value === "", "refused later: back to the conversation the answer named");
  await send6("已在运行", said("rejected", { restoreKey: "Q" }));
  assert(st6.map.get("Q")?.text === "已在运行" && i6.value === "", "restoreKey: where the answer named");
  assert(sent6.length === 5, "each sent once, none again by itself");
  // Never put back (the offer timed out, closed, pushed out: the toast's unused): its file's preview let go, nothing back.
  revoked.length = 0;
  await send6("没取回", said("unknown"));
  assert(!revoked.length && typeof acts.at(-1)?.unused === "function", "unknown: its file held while the offer stands");
  acts.at(-1).unused();
  assert(revoked.length === 1 && revoked[0] === fa && i6.value === "" && !f6._files.length, "never put back: let go, the composer untouched");

  // Sent from A, the composer gone on to B (another worker, a new run on the same pane): A's refusal never lands in B.
  let s7 = "A7", fail7;
  const f7 = withFiles(mkForm()), i7 = mkInput(), st7 = store();
  const c7 = bindComposer(f7, i7, () => new Promise((ok, no) => { fail7 = no; }), null, { drafts: st7, scope: () => s7 });
  i7.value = "给 A 的";
  const p7 = submit(f7);
  s7 = "B7"; c7.syncScope();
  i7.value = "B 的草稿";
  fail7(Object.assign(new Error("x"), { delivery: "rejected" }));
  await p7;
  assert(i7.value === "B 的草稿" && st7.map.get("A7")?.text === "给 A 的", "A's message stays A's: " + i7.value);
  process.stdout.write("ok");
})().catch((e) => { process.stdout.write("FAIL " + (e && e.stack || e)); process.exitCode = 1; });
`
