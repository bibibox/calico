package web

import "testing"

// A live view with older pages loaded: append_text and suffix patches, many to a frame, never read the joined list's
// head; the grouping's and the worker sign's prefixes are cut back to the lowest place written, each on its own; a
// list replaced or a plain one changed in place is signed whole, as a fresh list of the same messages.
func TestChatPrefixPatchesSkipHead(t *testing.T) {
	t.Parallel()
	script := `
const assert = require("node:assert/strict");
const scroller = () => null, nearBottom = () => true, capturePrependAnchors = () => [];
const getThreadEarlierCache = () => null, clearThreadEarlierCache = () => {}, tlIsPlanToolName = () => false;
` + projJSCut(t, "12a-stream-pacer.js", "  const _msgSigCache", "  // A grouped turn never changes") +
		projJSCut(t, "12b-agent-chat-stream.js", "  function samePatchMsg(", "  const earlierCursor") + `
const say = (turn, text, kind = "assistant") => ({ kind, turn_id: "turn-" + turn, text });
const sign = (list) => workerMsgsRawSig(list, 0, null);
const el = {};
applyPatch(el, { base: 10, from: 10, earlier: 10, msgs: [say(10, "ask", "user"), say(10, "a"), say(12, "more", "user"), say(12, "b")] });
el._older = [say(0, "first", "user"), say(0, "x"), say(4, "y", "user")]; // a page loaded (loadEarlier)
el._olderEarlier = 0;
const all = threadMsgs(el);
assert.equal(all.length, 7);
el._grp = { list: all, n: all.length }; // as drawThread's grouping leaves a live view's list
sign(all);
let reads = 0;
const head = all[0];
Object.defineProperty(all, 0, { get() { reads++; return head; }, enumerable: true, configurable: true });

assert.equal(applyPatch(el, { base: 10, pos: 13, append_text: "+" }), all, "append_text goes on in place");
assert.equal(el._grp.n, 6, "grouping stands short of the message written");
const s1 = sign(all); // signed between patches, grouped only after them
assert.equal(el._grp.n, 6, "a sign leaves the grouping's prefix as it was");
applyPatch(el, { base: 10, from: 12, msgs: [say(12, "more", "user"), say(12, "b2")] });
applyPatch(el, { base: 10, pos: 13, append_text: "!" });
assert.equal(threadMsgs(el), all, "a suffix goes on in place too");
assert.equal(el._grp.n, 5, "two patches to a frame: the lowest place written");
const s2 = sign(all);
assert.equal(reads, 0, "the head is never read");
assert.equal(all[6].text, "b2!");
assert.notEqual(s2, s1);
assert.equal(s2, sign(all.slice()), "signs as a fresh list of the same messages");

applyPatch(el, { base: 0, from: 0, msgs: [say(20, "new", "user")] }); // another transcript: a fresh view
const next = threadMsgs(el);
assert.ok(next !== all && next.length === 1, "a list replaced");
assert.equal(sign(next), sign([say(20, "new", "user")]), "signed whole");

const plain = [say(1, "q", "user"), say(1, "r")];
const p1 = sign(plain);
plain[1] = say(1, "r2"); // no patch to say so
assert.equal(sign(plain), sign(plain.slice()), "a plain list is signed whole each time");
assert.notEqual(sign(plain), p1);
`
	if out, err := runNodeScript(t, t.TempDir(), script); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
