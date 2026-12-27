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

// What is unsent in the main chat and in each topic (text, files, the message replied to), the real code of the topic
// view and the composer in node: it stays where it was written while another is shown, and is there again after an
// earlier first message, a title given or changed and a reload; a send that fails goes back to where it was written.
func TestTopicDraftsStayWithTheirTopic(t *testing.T) {
	t.Parallel()
	script := composerDraftStubs + topicDraftStubs +
		cutJS(t, "20-input-menus-boot.js", "  function trackIME(", "  // Newline edit") +
		cutJS(t, "20-input-menus-boot.js", "  function bindComposer(", "  // Desktop composers edit in CodeMirror") +
		cutJS(t, "17-topic-view.js", "  const _tdReplies = new Map()", "  // What a message typed in a topic goes to") + topicDraftChecks
	out, err := runNodeScriptOutput(t, "", script)
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("topic drafts: %v\n%s", err, out)
	}
}

const topicDraftStubs = `
const stored = {};
const readDraftMapFromStore = (k) => new Map(stored[k] || []), writeDraftMapToStore = (k, m) => { stored[k] = new Map(m); };
const normalizeTopicKey = (s) => String(s || "").trim().toLowerCase();
const MAIN_DRAFT = "main";
let superDraftKey = MAIN_DRAFT, replyTo = null, superComposerCtrl = null, mainText = "", known = new Map();
const getMainComposerDraft = () => mainText, setMainComposerDraft = (v) => { mainText = v; };
const superInput = mkInput(), superForm = withFiles(mkForm()), superInputEl = () => superInput;
superForm._takeFiles = function () { return this._files.splice(0); };
let deleting = "";
const findChatEntryById = (id) => known.get(id) || null, isPendingChatDelete = (id) => id === deleting, cancelComposerReplyTarget = () => { replyTo = null; };
const setReply = (e, o = {}) => { replyTo = e ? { entry: e.id, who: e.role === "user" ? "你" : "Calico", mode: o.mode || "quote", text: o.excerptText || e.text, ...(o.excerptText ? { excerpt: true } : {}) } : null; };
`

const topicDraftChecks = `
(async () => {
  let fail;
  const bind = () => {
    superForm.on = {};
    superComposerCtrl = bindComposer(superForm, superInput, () => new Promise((_, no) => { fail = no; }), null, {
      scope: () => superDraftKey, onDraftChange: (v) => storeSuperDraft(superDraftKey, v), onParkedDraft: storeSuperDraft,
      beforeSend: () => { const quoted = replyTo; replyTo = null; return { quoted }; },
      onError: (ctx, key) => { if (key === superDraftKey) replyTo = ctx.quoted; else keepSuperReply(key, ctx.quoted); },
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
  const open = (root) => { const i = info(); known = i.byId; showSuperDraft(i.allThreads.get(root), i); };
  const close = () => showSuperDraft(null);
  const type = (v) => { superInput.value = v; storeSuperDraft(superDraftKey, v); };
  const quote = (id, text) => setReply({ id }, text ? { excerptText: text } : {});
  const reload = () => {
    superInput.value = "";
    superForm._files = [];
    _tdDraftRoots.clear();
    _tdReplies.clear();
    superDraftKey = MAIN_DRAFT;
    replyTo = null;
    bind();
  };
  const holds = (text, files, reply, when) => {
    const got = JSON.stringify([superInput.value, superForm._files.join(), replyTo?.entry || ""]), want = JSON.stringify([text, files, reply]);
    assert(got === want, when + ": got " + got + ", want " + want);
  };

  type("for the main chat");
  superForm._files.push("m.png");
  quote("e4", "some words");
  know(["Alpha", "e2", "e4"], ["Beta", "e9"]);
  open("e2");
  holds("", "", "", "a topic opened over a draft in the main chat");
  type("for alpha");
  superForm._files.push("a.png");
  quote("e4");
  open("e9");
  holds("", "", "", "a topic with nothing unsent");
  type("for beta");
  open("e2");
  holds("for alpha", "a.png", "e4", "back from another topic");
  close();
  holds("for the main chat", "m.png", "e4", "back in the main chat");
  assert(mainText === "for the main chat" && replyTo.text === "some words", "its stored text and the words quoted, as they were");
  know(["Alpha", "e1", "e2", "e4"], ["Beta", "e9"]);
  open("e1");
  holds("for alpha", "a.png", "e4", "reopened, its first known message now an earlier one");

  open("e9");
  quote("e9");
  let sent = submit(superForm);
  holds("", "", "", "sent");
  open("e1");
  fail(new Error("no"));
  await sent;
  holds("for alpha", "a.png", "e4", "another topic's failed send");
  assert(stored["draft.threads"].get("#beta") === "for beta", "a failed message is in storage again though its topic isn't shown");
  open("e9");
  holds("for beta", "", "e9", "the failed message, back in its topic");

  sent = submit(superForm);
  moveThreadDraft("#beta", "#bravo");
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
  moveThreadDraft("#gamma", "#bravo"); // merged into one with a draft of its own, in storage alone
  know(["Bravo", "e1", "e2", "e4", "e9"]);
  assert(/for alpha/.test(superInput.value) && /for beta/.test(superInput.value), "merged topics keep both drafts: " + superInput.value);
  assert(stored["draft.threads"].get("#bravo") === superInput.value, "and store what is shown");
  reload();
  know(["Charlie", "e1", "e2", "e4", "e9"]);
  open("e1");
  assert(/for alpha/.test(superInput.value) && /for beta/.test(superInput.value), "renamed in another tab while this one was away: " + superInput.value);

  // Alpha and Beta renamed one after the other in another tab: Beta to Gamma, then Alpha to Beta.
  for (const k in stored) delete stored[k];
  reload();
  know(["Alpha", "e1", "e2"], ["Beta", "e9"]);
  open("e1");
  type("one");
  superForm._files.push("one.png");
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
  superForm._files = [];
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

  // The message replied to is on a page not loaded when the topic opens again: it is still replied to, as it was shown.
  setReply({ id: "e2", role: "user", text: "all of e2" });
  close();
  know(["Beta", "e1"], ["Gamma", "e9"]);
  open("e1");
  assert(replyTo?.entry === "e2" && replyTo.who === "你" && replyTo.text === "all of e2" && !replyTo.excerpt, "a reply to a message not loaded now: " + JSON.stringify(replyTo));
  quote("e2", "of e2");
  close();
  open("e1");
  assert(replyTo?.excerpt && replyTo.text === "of e2", "and the words quoted of it");
  // Being deleted, it is let go, and no excerpt of it goes with another.
  close();
  deleting = "e2";
  open("e1");
  assert(replyTo === null, "a reply to a message deleted is dropped");
  deleting = "";

  // Its topic is gone: what was written for it goes to the main chat, in front of what is there.
  type("for a topic gone");
  superForm._files.push("g.png");
  quote("e1");
  close();
  type("for the main chat");
  takeInGoneDraft("#beta");
  holds("for a topic gone\nfor the main chat", "g.png", "", "a gone topic's draft");
  assert(!superComposerCtrl.hasParkedDraft("main") && !hasParkedReply() && !stored["draft.threads"].has("#beta"), "and nothing of it is left");
  superForm._files = [];
  type("");
  open("e1");
  type("one more");
  // The same with another topic shown since a reload, the main chat's own text only in storage.
  know(["Beta", "e1"], ["Gamma", "e9"]);
  mainText = "kept for the main chat";
  stored["draft.threads"].set("#delta", "for delta");
  takeInGoneDraft("#delta", MAIN_DRAFT);
  assert(mainText === "for delta\nkept for the main chat" && superInput.value === "one more", "both texts in the main chat: " + mainText);
  close();
  type("");
  open("e1");
  // Both windows held the draft, and the other has moved it to the new title before this one.
  stored["draft.threads"].set("#zeta", "one more");
  stored["draft.threads"].delete("#beta");
  moveThreadDraft("#beta", "#zeta");
  assert(superInput.value === "one more", "the same draft once: " + superInput.value);
  moveThreadDraft("#zeta", "#beta");
  // The same where the new title had a draft of its own, and for one longer than storage keeps.
  stored["draft.threads"].set("#zeta", "for zeta\none more");
  stored["draft.threads"].delete("#beta");
  moveThreadDraft("#beta", "#zeta");
  assert(superInput.value === "for zeta\none more" && stored["draft.threads"].get("#zeta") === superInput.value, "each draft once: " + superInput.value);
  moveThreadDraft("#zeta", "#beta");
  type("one more");
  stored["draft.threads"].set("#zeta", "one more\nfor zeta"); // the other window didn't have the topic shown
  stored["draft.threads"].delete("#beta");
  moveThreadDraft("#beta", "#zeta");
  assert(superInput.value === "for zeta\none more", "each draft once, whichever came first: " + superInput.value);
  moveThreadDraft("#zeta", "#beta");
  type("x".repeat(40000));
  stored["draft.threads"].set("#zeta", "x".repeat(32768));
  stored["draft.threads"].delete("#beta");
  moveThreadDraft("#beta", "#zeta");
  assert(superInput.value.length === 40000, "the long one once, and whole: " + superInput.value.length);
  moveThreadDraft("#zeta", "#beta");
  type("one more");

  // A topic that only had workers gets its first message, then is renamed elsewhere.
  _tdDraftRoots.set("#beta", "topic:beta");
  writeDraftMapToStore("draft.threads.roots", new Map([["#beta", "topic:beta"]]));
  setDraftRoot("#beta", "e1");
  reload();
  know(["Zeta", "e1"], ["Gamma", "e9"]);
  open("e1");
  holds("one more", "", "", "a draft from before its topic's first message");
  know(["Beta", "e1"], ["Gamma", "e9"]);
  open("e1");

  // A draft of before, kept by the first message: found, and followed after a rename elsewhere, never edited here.
  for (const k in stored) delete stored[k];
  stored["draft.threads"] = new Map([["e1", "old"]]);
  superComposerCtrl.take("#beta");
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
