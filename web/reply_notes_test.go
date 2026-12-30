package web

import "testing"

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
