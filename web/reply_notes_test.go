package web

import "testing"

func TestReplyNotePopover(t *testing.T) {
	t.Parallel()
	script := composerDraftStubs +
		cutJS(t, "20-input-menus-boot.js", "  function trackIME(", "  // Newline edit") +
		cutJS(t, "19b-reply-notes.js", "  function bindNoteKeys(", "  function replyNoteMessage(") + `
const window = {}, innerWidth = 390, innerHeight = 844, narrow = () => true;
const CSS = { supports: () => true }, esc = s => s, prefs = { sendKey: () => "enter" };
const rect = { left: 64, top: 300, bottom: 320, height: 20 }, range = { getBoundingClientRect: () => rect }, message = {};
const block = { isConnected: true, getBoundingClientRect: () => ({ top: 256, bottom: 336, height: 80 }) };
let resize, top = 50, bottom = 730, pop, input, add, saved;
const scrollEl = { getBoundingClientRect: () => ({ top, bottom }) };
class ResizeObserver { constructor(fn) { resize = fn; } observe() {} disconnect() {} }
const document = { body: { append() {} }, createElement() {
  input = Object.assign(mkInput(), { style: {}, setAttribute() {}, focus() { this.focused = true; } });
  add = { setAttribute() {} };
  return pop = {
    style: {}, setAttribute() {}, querySelector: s => s === "textarea" ? input : s === ".note-save" ? add : {},
    showModal() { this.open = true; }, close() { this.open = false; this.onclose(); }, remove() {},
    offsetWidth: 326, offsetHeight: 81, getBoundingClientRect: () => ({left:32, top:328, right:358, bottom:409}),
  };
} };
const open = start => editReplyNote({start, match:"重复", quote:"重复"}, {range, rect, block, message, scrollEl},
  (n, now) => { saved = [n.body, now]; });
open(1);
assert(add.disabled && pop.style.top === "344px", "an empty comment opens below the whole short paragraph");
bottom = 360; resize();
assert(parseFloat(pop.style.top) + pop.offsetHeight < block.getBoundingClientRect().top, "move above the paragraph when the keyboard shrinks the chat");
top = 200; resize();
assert(parseFloat(pop.style.top) + pop.offsetHeight < rect.top, "when the paragraph cannot fit, keep the selected line visible");
top = 50;
window.visualViewport = { height: 175 };
pop.offsetHeight = 112;
resize();
assert(parseFloat(pop.style.top) + pop.offsetHeight <= 165 && parseFloat(input.style.maxHeight) <= 42,
  "even if the chat is too short, the keyboard cannot cover the add button");
delete window.visualViewport;
input.value = "未写完"; input.oninput();
pop.onclick({ target:pop, clientX:1, clientY:1 });
assert(pop.open && input.focused, "the click of the tap that opened it only gives the text the focus");
pop.onpointerdown({ target:pop });
pop.onclick({ target:pop, clientX:1, clientY:1 });
assert(!saved && !pop.open, "dismissing the popover does not submit");
open(17);
assert(!input.value, "the same words at another offset have their own draft");
pop.close();
open(1);
assert(input.value === "未写完" && !add.disabled, "selecting the passage again resumes the draft");
add.onclick();
assert(!pop.open && saved[0] === "未写完" && saved[1] === false, "Add puts it in the composer without sending");
open(1);
assert(!input.value, "an added comment is no longer a pending draft");
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// A pending inline edit belongs to the same draft as its note. Even a programmatic
// submit must not send the old comment while the user is changing it.
func TestReplyNoteInlineEdit(t *testing.T) {
	t.Parallel()
	script := composerDraftStubs +
		cutJS(t, "20-input-menus-boot.js", "  function trackIME(", "  // Newline edit") +
		cutJS(t, "20-input-menus-boot.js", "  function bindComposer(", "  // Composers edit in CodeMirror") +
		cutJS(t, "19b-reply-notes.js", "  function replyNotesMessage(", "  function replyNoteAt(") +
		cutJS(t, "19b-reply-notes.js", "  function bindNoteKeys(", "  function editReplyNote(") +
		cutJS(t, "19b-reply-notes.js", "  function editNoteInRow(", "  function renderReplyNotes(") + `
const esc = s => s, sent = [], form = withFiles(mkForm()), draft = mkInput(), btn = mkForm();
let scope = "a", edit;
function renderReplyNotes(form, notes, change) {
  const note = notes.find(n => n.edit != null);
  if (!note) { edit = null; return; }
  edit = Object.assign(mkForm(), { setAttribute() {} });
  const row = { insertAdjacentHTML() {}, querySelector: s => s === "textarea" ? edit : {} };
  editNoteInRow(row, note, () => { delete note.edit; change(notes); });
}
const composer = bindComposer(form, draft, text => sent.push(text), null, { scope: () => scope, sendBtn: btn });
const key = (key, opts) => edit.onkeydown({ key, preventDefault() {}, stopPropagation() {}, ...opts });
const type = value => { edit.value = value; edit.oninput(); };
(async () => {
  draft.value = "补充";
  composer.putBack("a", "", [], [{quote:"原文", body:"旧批注", edit:"旧批注"}]);
  type("未完成");
  await submit(form);
  assert(!sent.length && btn.disabled && draft.value === "补充", "the old note stays unsent");
  scope = "b"; composer.syncScope();
  assert(!edit && !btn.disabled, "the other pane has its own composer");
  scope = "a"; composer.syncScope();
  assert(edit.value === "未完成" && btn.disabled, "the edit comes back");
  key("Escape");
  assert(!edit && composer.notes()[0].body === "旧批注", "cancel keeps the saved comment");

  composer.putBack("a", "", [], [{quote:"另一段", body:"待改", edit:"待改"}]);
  type("  ");
  key("Enter");
  assert(edit, "blank comments cannot replace a note");
  type("新批注");
  key("Enter", { isComposing: true });
  key("Enter", { shiftKey: true });
  assert(edit && !sent.length, "IME and line breaks do not commit");
  key("Enter");
  assert(!edit && !btn.disabled && !sent.length, "saving the row does not send");
  await submit(form);
  assert(sent.length === 1 && sent[0] === "> 另一段\n\n新批注\n\n> 原文\n\n旧批注\n\n补充", "only saved comments and the draft are submitted");
})().catch(e => { console.error(e); process.exitCode = 1; });
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
