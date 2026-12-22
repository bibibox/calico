// Shift-Enter in the composer: continue Markdown lists/quotes and Chinese-style
// numbered lines, otherwise a plain newline that keeps the indentation.
import { insertNewlineKeepIndent, isolateHistory } from '@codemirror/commands';
import { insertNewlineContinueMarkupCommand } from '@codemirror/lang-markdown';
import { syntaxTree } from '@codemirror/language';
import { pasteFolds, touches } from './paste-fold.mjs';

const continueMarkdown = insertNewlineContinueMarkupCommand({ nonTightLists: false });

// "1、内容" or "1.内容" (no space, which Markdown does not treat as a list).
// "1、2、3", "1.5", "1.2.3" and "1.txt" stay plain text.
function cnItem(text) {
  const m = /^(\s*)(\d{1,9})([.、])(\s*)/.exec(text);
  if (!m) return null;
  const rest = text.slice(m[0].length);
  if (m[3] === '、' ? /^\d/.test(rest) : m[4] || /^[\x00-\x7f]/.test(rest)) return null;
  return { indent: m[1], raw: m[2], num: +m[2], delim: m[3], space: m[4], len: m[0].length, empty: !rest };
}

// "01" + 1 → "02": keep zero padding when the source used it.
function bump(raw, delta) {
  const s = String(+raw + delta);
  return raw.length > 1 && raw[0] === '0' ? s.padStart(raw.length, '0') : s;
}

const sameList = (a, b) => !!a && !!b && a.indent === b.indent && a.delim === b.delim;

function inCode(state, pos) {
  for (let n = syntaxTree(state).resolveInner(pos, -1); n; n = n.parent)
    if (n.name === 'FencedCode' || n.name === 'CodeBlock') return true;
  return false;
}

// Bump (or lower) the numbers of the items after `lineNo` while they keep counting up from `item`.
function renumber(doc, lineNo, item, delta, changes) {
  for (let n = lineNo + 1, want = item.num + 1; n <= doc.lines; n++, want++) {
    const line = doc.line(n), next = cnItem(line.text);
    if (!sameList(next, item) || next.num !== want) return;
    const at = line.from + next.indent.length;
    changes.push({ from: at, to: at + next.raw.length, insert: bump(next.raw, delta) });
  }
}

const MD_ITEM = /^\s*(?:[-+*]|\d{1,9}[.)])(?: +\[[ xX]\])? +/;

// Cursor right after the marker of a non-empty Markdown item ("1. |内容"): the item splits there as in
// the textarea ("1. " stays, "2. |内容" below, later items renumbered). Markdown continuation does the
// rest, but would also trim the space it leaves behind. Chinese-style items split in continueCnList.
function splitAtMarker({ state, dispatch }) {
  const { head } = state.selection.main;
  const line = state.doc.lineAt(head), md = MD_ITEM.exec(line.text);
  if (!md || md[0].length !== head - line.from || !/\S/.test(line.text.slice(md[0].length))) return false;
  let tr = null;
  if (!continueMarkdown({ state, dispatch: t => { tr = t; } })) return false;
  const changes = [];
  let anchor = head;
  tr.changes.iterChanges((from, to, _f, _t, text) => {
    if (to === head) {
      changes.push({ from: head, insert: text });
      anchor = head + text.length;
    } else changes.push({ from, to, insert: text });
  });
  dispatch(state.update({ changes, selection: { anchor } }));
  return true;
}

function continueCnList({ state, dispatch }) {
  const { head, empty } = state.selection.main;
  const line = state.doc.lineAt(head), item = cnItem(line.text);
  if (!empty || !item || head - line.from < item.len || inCode(state, head)) return false;
  const changes = [];
  if (item.empty) {
    // Enter on an empty item leaves the list, as Markdown lists do.
    const prev = line.number > 1 && cnItem(state.doc.line(line.number - 1).text);
    if (!sameList(prev, item)) return false;
    changes.push({ from: line.from, to: line.to });
    renumber(state.doc, line.number, item, -1, changes);
    dispatch(state.update({ changes, selection: { anchor: line.from } }));
    return true;
  }
  let from = head;
  while (from > line.from + item.len && /\s/.test(state.doc.sliceString(from - 1, from))) from--;
  const insert = state.lineBreak + item.indent + bump(item.raw, 1) + item.delim + item.space;
  changes.push({ from, to: head, insert });
  renumber(state.doc, line.number, item, 1, changes);
  dispatch(state.update({ changes, selection: { anchor: from + insert.length } }));
  return true;
}

const steps = [splitAtMarker, continueMarkdown, continueCnList, insertNewlineKeepIndent];

// Continuation must not read or rewrite folded paste text: a line that starts
// inside a fold, or edits (whitespace trim, renumbering) reaching into one.
function touchesFold(state, changes) {
  const folds = state.field(pasteFolds, false);
  if (!folds) return false;
  const { head } = state.selection.main, lineFrom = state.doc.lineAt(head).from;
  let hit = false;
  folds.between(lineFrom, state.doc.length, (f, t) => {
    if ((f < head && t > lineFrom) || touches(changes, f, t)) hit = true;
  });
  return hit;
}

/** Shift-Enter command. The whole newline, numbering included, is one undo step. */
export function insertNewline(view) {
  const { state } = view;
  let tr = null;
  const capture = { state, dispatch: t => { tr = t; } };
  if (!steps.some(cmd => cmd(capture)) || !tr) return false;
  if (touchesFold(state, tr.changes)) tr = state.update(state.replaceSelection(state.lineBreak));
  view.dispatch(state.update({
    changes: tr.changes,
    selection: tr.selection,
    scrollIntoView: true,
    userEvent: 'input',
    annotations: isolateHistory.of('full'),
  }));
  return true;
}
