package web

import (
	"strings"
	"testing"
)

// cutJS is the code of a web/js file from one text up to the next occurrence of another.
func cutJS(t *testing.T, file, from, until string) string {
	t.Helper()
	b, err := rawFS.ReadFile("js/" + file)
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	i := strings.Index(src, from)
	j := strings.Index(src[max(i, 0):], until)
	if i < 0 || j < 0 {
		t.Fatalf("%s: %q … %q not found", file, from, until)
	}
	return src[i : i+j]
}

// What is unsent in a topic (text, files, the message replied to), the real drawer and composer code in node: it is
// there again after another topic, a closed drawer, an earlier first message, a title given or changed and a reload;
// a send that fails goes back to the topic it was written in.
func TestTopicDraftsStayWithTheirTopic(t *testing.T) {
	t.Parallel()
	script := composerDraftStubs + topicDraftStubs +
		cutJS(t, "20-input-menus-boot.js", "  function trackIME(", "  // Newline edit") +
		cutJS(t, "20-input-menus-boot.js", "  function bindComposer(", "  // Desktop composers edit in CodeMirror") +
		cutJS(t, "17-thread-drawer.js", "  // Read anew each time: other tabs", "  function focusThreadDrawerInput(") + topicDraftChecks
	out, err := runNodeScriptOutput(t, "", script)
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("topic drafts: %v\n%s", err, out)
	}
}

const topicDraftStubs = `
const stored = {};
const readDraftMapFromStore = (k) => new Map(stored[k] || []), writeDraftMapToStore = (k, m) => { stored[k] = new Map(m); };
const normalizeTopicKey = (s) => String(s || "").trim().toLowerCase(), growThreadInput = () => {}, syncThreadSendBtn = () => {}, resetCompositionGuard = () => {};
const __S = { activeThreadRoot: null, tdDraftRoot: null, drawerReplyTarget: null, drawerReplyExcerpt: "" };
const tdInput = mkInput(), tdForm = withFiles(mkForm());
tdForm._takeFiles = function () { return this._files.splice(0); };
let tdComposerCtrl = null;
`

const topicDraftChecks = `
(async () => {
  let fail;
  const bind = () => {
    tdForm.on = {};
    tdComposerCtrl = bindComposer(tdForm, tdInput, () => new Promise((_, no) => { fail = no; }), null, {
      scope: () => _tdDraftKey, onDraftChange: (v) => setThreadDraft(__S.activeThreadRoot, v), onParkedDraft: storeThreadDraft,
      beforeSend: () => { const reply = { target: __S.drawerReplyTarget, excerpt: "" }; __S.drawerReplyTarget = null; return { reply }; },
      onError: (ctx, key) => { if (__S.activeThreadRoot && key === _tdDraftKey) __S.drawerReplyTarget = ctx.reply.target; else _tdReplies.set(key, ctx.reply); },
    });
  };
  bind();
  // The threads as the page knows them: messages, the first one leading, and a title.
  let threads = [];
  const know = (...list) => { threads = list; };
  const info = () => ({
    allThreads: new Map(threads.map(([topic, ...ids]) => [ids[0], { rootId: ids[0], topic }])),
    byId: new Map(threads.flatMap(([, ...ids]) => ids.map((id) => [id, { id }]))),
    allMsgToRoot: new Map(threads.flatMap(([, ...ids]) => ids.map((id) => [id, ids[0]]))),
  });
  const open = (root) => { const i = info(); showThreadDraft(i.allThreads.get(root), i); __S.activeThreadRoot = root; };
  const close = () => { stashThreadReply(); __S.activeThreadRoot = null; __S.drawerReplyTarget = null; __S.drawerReplyExcerpt = ""; };
  const type = (v) => { tdInput.value = v; setThreadDraft(__S.activeThreadRoot, v); };
  const reload = () => {
    tdInput.value = "";
    tdForm._files = [];
    _tdDraftRoots.clear();
    _tdDraftKey = "";
    _tdReplies.clear();
    __S.activeThreadRoot = __S.drawerReplyTarget = null;
    bind();
  };
  const holds = (text, files, reply, when) => {
    const got = JSON.stringify([tdInput.value, tdForm._files.join(), __S.drawerReplyTarget || ""]), want = JSON.stringify([text, files, reply]);
    assert(got === want, when + ": got " + got + ", want " + want);
  };

  know(["Alpha", "e2", "e4"], ["Beta", "e9"]);
  open("e2");
  type("for alpha");
  tdForm._files.push("a.png");
  __S.drawerReplyTarget = "e4";
  open("e9");
  holds("", "", "", "a topic with nothing unsent");
  type("for beta");
  open("e2");
  holds("for alpha", "a.png", "e4", "back from another topic");
  close();
  know(["Alpha", "e1", "e2", "e4"], ["Beta", "e9"]);
  open("e1");
  holds("for alpha", "a.png", "e4", "reopened, its first known message now an earlier one");

  open("e9");
  __S.drawerReplyTarget = "e9";
  let sent = submit(tdForm);
  holds("", "", "", "sent");
  open("e1");
  fail(new Error("no"));
  await sent;
  holds("for alpha", "a.png", "e4", "another topic's failed send");
  assert(stored["draft.threads"].get("#beta") === "for beta", "a failed message is in storage again though its topic isn't shown");
  open("e9");
  holds("for beta", "", "e9", "the failed message, back in its topic");

  sent = submit(tdForm);
  moveThreadDraft(topicDraftKey("Beta"), topicDraftKey("Bravo"));
  fail(new Error("no"));
  await sent;
  holds("for beta", "", "e9", "renamed while its message was out");
  know(["Alpha", "e1", "e2", "e4"], ["Bravo", "e9"]);

  open("e1");
  know(["Gamma", "e1", "e2", "e4"], ["Bravo", "e9"], ["Alpha", "e30"]);
  open("e30");
  holds("", "", "", "a new topic of the title another tab gave up");
  open("e1");
  holds("for alpha", "a.png", "e4", "renamed in another tab");

  know(["Gamma", "e1", "e2", "e4"], ["Bravo", "e9"], ["", "e20", "e21"]);
  open("e20");
  type("untitled");
  open("e9");
  know(["Gamma", "e1", "e2", "e4"], ["Bravo", "e9"], ["Named now", "e19", "e20", "e21"]);
  open("e19");
  holds("untitled", "", "", "an untitled thread, titled since, with an earlier first message");

  reload();
  open("e1");
  holds("for alpha", "", "", "after a reload");
  moveThreadDraft(topicDraftKey("Gamma"), topicDraftKey("Bravo")); // merged into one with a draft of its own, in storage alone
  know(["Bravo", "e1", "e2", "e4", "e9"]);
  assert(/for alpha/.test(tdInput.value) && /for beta/.test(tdInput.value), "merged topics keep both drafts: " + tdInput.value);
  assert(stored["draft.threads"].get("#bravo") === tdInput.value, "and store what is shown");
  reload();
  know(["Charlie", "e1", "e2", "e4", "e9"]);
  open("e1");
  assert(/for alpha/.test(tdInput.value) && /for beta/.test(tdInput.value), "renamed in another tab while this one was away: " + tdInput.value);

  // Alpha and Beta renamed one after the other in another tab: Beta to Gamma, then Alpha to Beta.
  for (const k in stored) delete stored[k];
  reload();
  know(["Alpha", "e1", "e2"], ["Beta", "e9"]);
  open("e1");
  type("one");
  tdForm._files.push("one.png");
  open("e9");
  type("nine");
  close();
  know(["Beta", "e1", "e2"], ["Gamma", "e9"]);
  open("e1");
  holds("one", "one.png", "", "titles passed on: the first");
  open("e9");
  holds("nine", "", "", "titles passed on: the second");

  // Another tab wrote a draft since this one last read them: opening a topic keeps it.
  stored["draft.threads"].set("#other", "theirs");
  close();
  open("e1");
  type("one more");
  assert(stored["draft.threads"].get("#other") === "theirs", "another tab's draft kept");

  // The same topic, written on in another tab: opening it here stores nothing over that.
  stored["draft.threads"].set("#beta", "newer");
  close();
  open("e1");
  assert(stored["draft.threads"].get("#beta") === "newer", "another tab's text of the same topic kept");
  type("one more");

  // Titles passed on in another tab, with a draft written there under the first: it stays where it was written.
  open("e9");
  type("");
  open("e1");
  type("");
  tdForm._files = [];
  close();
  know(["Gamma", "e1", "e2"], ["Epsilon", "e9"]);
  stored["draft.threads"] = new Map([["#gamma", "written there"]]);
  stored["draft.threads.roots"] = new Map([["#gamma", "e1"]]);
  open("e1");
  holds("written there", "", "", "a draft of another tab, under a title this one knew elsewhere");
  type("one more");
  close();
  know(["Beta", "e1", "e2"], ["Gamma", "e9"]);
  open("e1");

  // The message replied to is gone by the time the topic opens again: no excerpt of it goes with another.
  __S.drawerReplyTarget = "e2";
  __S.drawerReplyExcerpt = "of e2";
  close();
  know(["Beta", "e1"], ["Gamma", "e9"]);
  open("e1");
  assert(__S.drawerReplyTarget === null && __S.drawerReplyExcerpt === "", "a reply to a message gone is dropped");

  // A draft of before, kept by the first message: found, and followed after a rename elsewhere, never edited here.
  for (const k in stored) delete stored[k];
  stored["draft.threads"] = new Map([["e1", "old"]]);
  tdComposerCtrl.take("#beta");
  reload();
  open("e1");
  holds("old", "", "", "a draft kept by its first message");
  reload();
  know(["Delta", "e1"], ["Gamma", "e9"]);
  open("e1");
  holds("old", "", "", "and renamed elsewhere after a reload");
  console.log("ok");
})().catch((e) => { console.log(e.message); process.exit(1); });
`
