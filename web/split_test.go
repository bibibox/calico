package web

import "testing"

// Two pages with the real split bridge, composers and quote insertion. A closed page leaves its
// session's draft for the next editor that shows it, even if that editor is in the first column.
func TestSplitSessionDrafts(t *testing.T) {
	t.Parallel()
	module, err := rawFS.ReadFile("js/12g-split.js")
	if err != nil {
		t.Fatal(err)
	}
	pages := composerDraftStubs + `
const renderReplyNotes = () => {}, editReplyNote = (n, rect, save) => save(n);
const agents = ["a", "b", "c"].map((id) => ({ id, sid: id, session: id, is_agent: true }));
const hist = [{ id: "ended", sid: "b" }], ext = [], find = (id) => agents.find(a => a.id === id);
const sidOf = (x) => x?.sid, curMode = () => "chat", sessionCiteTarget = (x) => "/s/test/" + x.session;
const sanitizeCiteLabel = String, insertPastedText = (el, s) => { el.value += s; };
const syncSidePanel = () => {}, syncPaneView = () => {}, syncSeenView = () => {}, markPaneSeen = () => {};
const sideChat = { open: new Map() }, location = {}, MAX_UPLOAD_BYTES = 100;
const hasUpdateDraft = () => false, CSS = { escape: String }, ResizeObserver = class {};
function page(id, frameElement = null) {
  const window = { frameElement }, SIDE_PAGE = false, SPLIT_PAGE = !!frameElement;
  let splitPassive = false, splitCovered = false, current = id, hash = "#/p/" + id, view = "pane";
  const form = withFiles(mkForm()), editor = Object.assign(mkInput(), { form, focus() {} });
  const paneInputEl = () => editor, tx = (_, s, data) => s.replace("{name}", data?.name);
  const ui = { classList: { toggle() {} }, style: { setProperty() {} }, clientWidth: 1100, setAttribute() {}, showModal() {}, append() {}, contains() {}, focus() {} };
  const $ = (q) => q === ".send" ? null : q === "#d-name" ? { textContent: current } : q === "#composer" ? form : ui;
  const document = { createElement: () => ({ remove() {} }), querySelectorAll: () => [], addEventListener() {} };
  const replaceHash = (h) => { hash = h; };
  function route() {
    if (splitRoute(hash, "pane")) return;
    current = hash.slice(4);
    syncSplitRoute();
    paneComposer.syncScope();
  }
` + cutJS(t, "01-auth-state-notify.js", "  const sessionDrafts =", "  // Panes an answer") +
		cutJS(t, "20-input-menus-boot.js", "    const uploads = form._uploads = new Map();", "    const iconFor =") +
		cutJS(t, "20-input-menus-boot.js", "  function trackIME(", "  // Newline edit") +
		cutJS(t, "20-input-menus-boot.js", "  function bindComposer(", "  // Composers edit in CodeMirror") +
		cutJS(t, "20-input-menus-boot.js", "  function quoteIntoDraft(", "  var closeSelectionBar") +
		string(module) + `
  let later;
  const xComposer = null, paneComposer = bindComposer(form, editor, text => { sent.push(text); return { later }; }, null, { scope: () => current, drafts: sessionDrafts });
  if (SPLIT_PAGE) initSplit();
  paneComposer.syncScope();
  return { editor, split, quoteAcross, openSplit, closeSplit, splitAction, splitFocusSession, trackUpload, openSplitApproval, sideChat, location,
    comment() { paneComposer.comment({ quote: "B", body: "note" }); },
    localNotes() { const ns = paneComposer.notes(); return ns instanceof Array && ns[0] instanceof Object && ns[0].body; },
    sendLater(p) { later = p; return submit(form); }, sending: paneComposer.isSending,
    upload() {
      const f = { uploading: true };
      f.done = trackUpload(f, new Promise(() => {}), { size: 12 });
      form._files.push(f);
      return f;
    },
    go(h) { replaceHash(h); route(); }, hash: () => hash, covered: () => splitCovered };
}
`
	script := `
const assert = require("node:assert"), vm = require("node:vm"), sent = [];
const page = (id, frame) => vm.runInNewContext(process.argv[1] + "\npage(id, frame)", { id, frame, sent, queueMicrotask });
const a = page("a");
a.editor.value = "draft A";
a.openSplit("#/p/a");
assert(!a.split.frame, "cannot pair a session with itself");
a.openSplit("#/p/b");
const b = page("b", a.split.frame);
b.editor.value = "draft B";
b.openSplit("#/p/c");
assert(!b.split.frame, "embedded pages cannot nest a third session");
a.quoteAcross("first");
assert(b.editor.value === "draft B\n\n> 来自「[a](#/s/test/a)」\n> first\n\n", "source and quote append to B");
b.quoteAcross("second");
assert(a.editor.value.endsWith("> second\n\n") && !sent.length, "quotes only enter drafts");
a.splitAction("solo", false);
assert(b.covered() && a.splitFocusSession("#/h/ended") && !b.covered(), "another route for the same session reveals its existing column");
a.go("#/p/b");
assert(a.hash() === "#/p/a" && b.hash() === "#/p/b", "an in-page link cannot open the other editor twice");
a.openSplit("#/p/c");
assert(!b.editor.value && a.editor.value.startsWith("draft A"), "changing the second session leaves the first alone");
a.openSplit("#/p/b");
b.comment();
const draft = b.editor.value, file = { uploading: true };
b.editor.form._files.push(file);
let finish;
const upload = b.trackUpload(file, new Promise(resolve => { finish = resolve; }));
a.openSplit("#/p/c");
assert(!a.closeSplit() && a.split.frame, "B's upload keeps the frame alive after switching to C");
Object.assign(file, { uploading: false, path: "attachment" });
finish();
upload.then(async () => {
  assert(a.closeSplit() && !a.split.frame, "the frame can close after B's upload completes");
  a.go("#/p/b");
  assert.equal(a.localNotes(), "note", "the list and its notes leave the old window");
  assert(a.editor.value === draft && a.editor.form._files[0].path === "attachment", "draft and files survive closing the frame");
  a.go("#/p/a");
  assert(a.editor.value.startsWith("draft A") && !sent.length, "switching sessions never sends");
  a.openSplit("#/p/b");
  page("b", a.split.frame).openSplitApproval("keyB", "waiting");
  assert(!a.split.frame && a.location.hash === "#/p/b" && a.sideChat.open.get("keyB") === "waiting", "a waiting side chat opens on its own source");

  a.openSplit("#/p/c");
  const c = page("c", a.split.frame);
  c.editor.value = "resume text";
  let refuse;
  await c.sendLater(new Promise((_, reject) => { refuse = reject; }));
  assert(!c.sending() && !a.closeSplit(), "an early pane unlocks input but its delivery still needs the frame");
  refuse({ delivery: "rejected" });
  await new Promise(setImmediate);
  assert(c.editor.value === "resume text" && a.closeSplit(), "the late refusal restores the draft before closing");

  a.openSplit("#/p/c");
  const next = page("c", a.split.frame), remote = next.upload();
  let settled = false;
  remote.done.then(() => { settled = true; });
  a.openSplit("#/p/b");
  a.go("#/p/c");
  const local = a.upload();
  a.closeSplit(true);
  await new Promise(setImmediate);
  const [lost, kept] = a.editor.form._files;
  assert(settled && !lost.uploading && !lost.done && lost.err && lost.retryable && lost.blob.size === 12, "the departed window releases waiters and leaves its file retryable");
  assert(kept === local && kept.uploading && !kept.err && a.editor.value === "resume text", "the same draft keeps its local upload and text");
});
`
	if out, err := runNodeScript(t, "", script, pages); err != nil {
		t.Fatalf("split sessions: %v\n%s", err, out)
	}
}
