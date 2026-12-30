// CodeMirror 6 core of the composers (composerEditor in web/js/20-input-menus-boot.js), bundled as
// window.CalicoCM into web/vendor/cm-composer.js by `npm run build`.
//
//   const c = CalicoCM.mount(el, {
//     keys: [{ key: 'Enter', run: send }],   // host bindings, highest precedence
//     placeholder: '…',                      // or view => element, for live text
//     pasteLabel: ({ lines, chars }) => lines >= 10 ? `[粘贴 ${lines} 行]` : `[粘贴 ${chars} 字符]`,
//     citePill: (label, target) => html,     // `[label](#target)` shown as this pill, "" for none
//     onChange: view => {},                  // doc edits only, not swap()
//   });
//   const prev = c.swap(drafts.get(pane) ?? c.createState(text, from, to));  // per-pane state, undo and folds included
//   c.view.dispatch(CalicoCM.prepend(text));  // put a failed send back, outside undo history
//   c.getText(); c.focus();
//
// Shift-Enter runs insertNewline; Ctrl-Shift-] / Cmd-Alt-] runs expandPaste. Enter and
// Mod-Enter are left to the host (send / newline by preference).
import { defaultKeymap, history, historyKeymap } from '@codemirror/commands';
import { markdownLanguage } from '@codemirror/lang-markdown';
import { EditorState, Prec, Transaction } from '@codemirror/state';
import { EditorView, keymap, placeholder as placeholderText } from '@codemirror/view';
import { citePill, citePills } from './cite-pill.mjs';
import { quotes } from './quote.mjs';
import { insertNewline } from './newline.mjs';
import { expandPaste, pasteFold, pasteFolds, pasteLabel } from './paste-fold.mjs';

export { insertNewline, expandPaste, pasteFolds, citePills };

/** Transaction spec that puts `text` in front of the doc without an undo step. */
export const prepend = text => ({ changes: { from: 0, insert: text }, annotations: Transaction.addToHistory.of(false) });

const theme = EditorView.theme({
  '&': { color: 'inherit', backgroundColor: 'transparent' },
  '&.cm-focused': { outline: 'none' },
  '.cm-scroller': { fontFamily: 'inherit', lineHeight: 'inherit', overflow: 'auto' },
  '.cm-content': { padding: '0', caretColor: 'currentColor' },
  '.cm-line': { padding: '0' },
  '.cm-placeholder': { color: 'inherit', opacity: '0.5' },
  '.cm-paste-fold': {
    padding: '0 6px',
    borderRadius: '4px',
    backgroundColor: 'rgba(127, 127, 127, 0.18)',
    cursor: 'pointer',
    whiteSpace: 'nowrap',
  },
});

/** Extensions shared by every state of one composer. */
export function extensions({ keys = [], placeholder = '', pasteLabel: label, citePill: pill, onChange } = {}) {
  return [
    Prec.highest(keymap.of(keys)),
    keymap.of([
      { key: 'Shift-Enter', run: insertNewline },
      { key: 'Ctrl-Shift-]', mac: 'Cmd-Alt-]', run: expandPaste },
      ...historyKeymap,
      ...defaultKeymap.filter(b => !/Enter$/.test(b.key || '')),
    ]),
    history(),
    // Parser only: markdown() would add its Enter keymap, URL-paste links and the HTML/CSS/JS sublanguages.
    markdownLanguage,
    pasteFold,
    label ? pasteLabel.of(label) : [],
    quotes,
    citePills,
    pill ? citePill.of(pill) : [],
    placeholder ? placeholderText(placeholder) : [],
    onChange ? EditorView.updateListener.of(u => { if (u.docChanged) onChange(u.view); }) : [],
    EditorView.lineWrapping,
    theme,
  ];
}

/** Mount the composer in `parent`; see the usage note at the top of this file. */
export function mount(parent, opts = {}) {
  const exts = extensions(opts);
  // Fresh doc, empty history; the selection defaults to the end of the text.
  const createState = (doc = '', anchor = doc.length, head = anchor) =>
    EditorState.create({ doc, selection: { anchor, head }, extensions: exts });
  const view = new EditorView({ parent, state: createState() });
  return {
    view,
    createState,
    swap(next) {
      const prev = view.state;
      view.setState(next);
      return prev;
    },
    getText: () => view.state.doc.toString(),
    focus: () => view.focus(),
  };
}
