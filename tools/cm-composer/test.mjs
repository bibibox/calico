// node --test test.mjs — state-level checks of the composer commands ("|" marks the cursor).
import assert from 'node:assert/strict';
import { test } from 'node:test';
import { deleteCharBackward, deleteCharForward, redo, undo } from '@codemirror/commands';
import { EditorState } from '@codemirror/state';
import { EditorView } from '@codemirror/view';
import { citePills, expandPaste, extensions, insertNewline, pasteFolds, prepend } from './entry.mjs';
import { quoteDecorations } from './quote.mjs';

const label = ({ lines, chars }) => (lines >= 10 ? `[粘贴 ${lines} 行]` : `[粘贴 ${chars} 字符]`);
const exts = extensions({ pasteLabel: label });

function editor(doc) {
  const at = doc.indexOf('|');
  const ed = { state: EditorState.create({ doc: doc.replace('|', ''), selection: { anchor: Math.max(at, 0) }, extensions: exts }) };
  ed.dispatch = tr => { ed.state = tr.state; };
  return ed;
}
const show = ({ state }) => {
  const p = state.selection.main.head;
  return state.doc.sliceString(0, p) + '|' + state.doc.sliceString(p);
};
const folds = ({ state }) => {
  const out = [];
  for (const it = state.field(pasteFolds).iter(); it.value; it.next()) out.push([it.from, it.to, it.value.spec.widget.label]);
  return out;
};
const type = (ed, text, userEvent = 'input.type') => {
  const { head } = ed.state.selection.main;
  ed.dispatch(ed.state.update({ changes: { from: head, insert: text }, selection: { anchor: head + text.length }, userEvent }));
};
const enter = (doc, n = 1) => {
  const ed = editor(doc);
  for (let i = 0; i < n; i++) assert.ok(insertNewline(ed));
  return show(ed);
};

test('newline continues, exits and renumbers lists', () => {
  const cases = [
    ['hello|', 1, 'hello\n|'],
    ['  indented|', 1, '  indented\n  |'],
    ['1. a|', 1, '1. a\n2. |'],
    ['1. a|', 2, '1. a\n|'],
    ['1. a|', 3, '1. a\n\n|'],
    ['- a|', 2, '- a\n|'],
    ['1. a|\n2. b\n3. c', 1, '1. a\n2. |\n3. b\n4. c'],
    ['1. a\n   - b|', 2, '1. a\n   - b\n2. |'],
    ['> quote|', 1, '> quote\n> |'],
    ['```\n  1. x|\n```', 1, '```\n  1. x\n  |\n```'],
    // Enter right after a marker splits the item there, as the textarea does.
    ['1. |内容', 1, '1. \n2. |内容'],
    ['1. |内容', 2, '1. \n2. \n3. |内容'],
    ['1. |a\n2. b', 1, '1. \n2. |a\n3. b'],
    ['- |内容', 1, '- \n- |内容'],
    ['1、|内容', 1, '1、\n2、|内容'],
    ['1.|内容\n2.乙', 1, '1.\n2.|内容\n3.乙'],
    ['```\n1. |x\n```', 1, '```\n1. \n|x\n```'],
  ];
  for (const [doc, n, want] of cases) assert.equal(enter(doc, n), want, JSON.stringify(doc));
});

test('newline continues Chinese-style numbering but not decimals or versions', () => {
  const cases = [
    ['1、内容|', 1, '1、内容\n2、|'],
    ['1、内容|', 2, '1、内容\n|'],
    ['1、内容|', 3, '1、内容\n\n|'],
    ['1、 内容|', 1, '1、 内容\n2、 |'],
    ['1.内容|', 1, '1.内容\n2.|'],
    ['1.内容|', 2, '1.内容\n|'],
    ['1、a|\n2、b\n3、c', 1, '1、a\n2、|\n3、b\n4、c'],
    ['01、甲|\n02、乙', 1, '01、甲\n02、|\n03、乙'],
    ['9、a|\n10、b', 1, '9、a\n10、|\n11、b'],
    ['1.5 倍|', 1, '1.5 倍\n|'],
    ['3.14|', 1, '3.14\n|'],
    ['1.2.3 版本|', 1, '1.2.3 版本\n|'],
    ['1.txt 文件|', 1, '1.txt 文件\n|'],
    ['1、2、3 都行|', 1, '1、2、3 都行\n|'],
    ['```\n1、x|\n```', 1, '```\n1、x\n|\n```'],
  ];
  for (const [doc, n, want] of cases) assert.equal(enter(doc, n), want, JSON.stringify(doc));
});

test('one undo reverts the whole newline, redo brings it back', () => {
  const ed = editor('1. a|');
  type(ed, 'x');
  insertNewline(ed);
  type(ed, 'y');
  assert.equal(show(ed), '1. ax\n2. y|');
  undo(ed);
  assert.equal(show(ed), '1. ax\n2. |');
  undo(ed);
  assert.equal(show(ed), '1. ax|');
  redo(ed);
  assert.equal(show(ed), '1. ax\n2. |');
});

test('prepend puts a failed send back in front, outside undo history', () => {
  const ed = editor('new|');
  ed.dispatch(ed.state.update(prepend('sent\n')));
  assert.equal(show(ed), 'sent\nnew|');
  assert.equal(undo(ed), false);
});

const block = n => Array.from({ length: n }, (_, i) => `line ${i}`).join('\n');

test('big pastes fold, short pastes and typing do not', () => {
  const ed = editor('ab|');
  type(ed, block(9), 'input.paste');
  type(ed, 'x'.repeat(999), 'input.paste');
  type(ed, block(20), 'input.type');
  assert.deepEqual(folds(ed), []);

  const big = editor('a|b');
  type(big, block(12), 'input.paste');
  const end = 1 + block(12).length;
  type(big, 'y'.repeat(1000), 'input.paste');
  assert.deepEqual(folds(big), [[1, end, '[粘贴 12 行]'], [end, end + 1000, '[粘贴 1000 字符]']]);
  assert.equal(big.state.doc.toString(), 'a' + block(12) + 'y'.repeat(1000) + 'b');

  big.dispatch(big.state.update({ changes: { from: 0, insert: 'zz' }, userEvent: 'input.type' }));
  assert.deepEqual(folds(big).map(f => f[0]), [3, end + 2]);
});

test('deleting a fold is one undoable step that restores the fold', () => {
  const ed = editor('a|b');
  type(ed, block(12), 'input.paste');
  const [[from, to]] = folds(ed);
  ed.dispatch(ed.state.update({ changes: { from, to }, userEvent: 'delete.backward' }));
  assert.equal(ed.state.doc.toString(), 'ab');
  assert.deepEqual(folds(ed), []);
  undo(ed);
  assert.deepEqual(folds(ed), [[from, to, '[粘贴 12 行]']]);
  redo(ed);
  assert.deepEqual(folds(ed), []);
  undo(ed);
  undo(ed);
  assert.equal(ed.state.doc.toString(), 'ab');
  redo(ed);
  assert.deepEqual(folds(ed), [[from, to, '[粘贴 12 行]']]);
});

test('newline next to a fold never rewrites or continues the folded text', () => {
  const pasted = '甲\n'.repeat(9) + '1. 乙   ';
  const ed = editor('|');
  type(ed, pasted, 'input.paste');
  assert.ok(insertNewline(ed));
  assert.equal(show(ed), pasted + '\n|');
  assert.deepEqual(folds(ed).map(f => f.slice(0, 2)), [[0, pasted.length]]);

  const list = Array.from({ length: 12 }, (_, i) => `${i + 2}. x`).join('\n');
  const below = editor('1. a\n|');
  type(below, list, 'input.paste');
  below.dispatch(below.state.update({ selection: { anchor: 4 } }));
  assert.ok(insertNewline(below));
  assert.equal(show(below), '1. a\n|\n' + list);
  assert.deepEqual(folds(below).map(f => f.slice(0, 2)), [[6, 6 + list.length]]);
});

test('expandPaste unfolds the block at the cursor and keeps the text', () => {
  const ed = editor('a|');
  type(ed, block(12), 'input.paste');
  assert.ok(expandPaste(ed));
  assert.deepEqual(folds(ed), []);
  assert.equal(ed.state.doc.toString(), 'a' + block(12));
  assert.equal(expandPaste(ed), false);
});

test('cite tokens show as atomic pills while the text stays as typed', () => {
  const pill = (label, target) => (/^#s\d+$/.test(target) ? '@' + label : '');
  const doc = '看下[甲](#s1) 和 [乙](#e2) ![图](#s3)';
  const ed = { state: EditorState.create({ doc, selection: { anchor: 10 }, extensions: extensions({ citePill: pill }) }) };
  ed.dispatch = tr => { ed.state = tr.state; };
  const pills = () => {
    const out = [];
    for (const it = ed.state.field(citePills).iter(); it.value; it.next()) out.push([it.from, it.to, it.value.spec.widget.html]);
    return out;
  };
  assert.deepEqual(pills(), [[2, 10, '@甲']], 'only the tokens the host names; images stay text');
  assert.equal(ed.state.doc.toString(), doc);

  type(ed, ' ');
  assert.deepEqual(pills(), [[2, 10, '@甲']], 'typing beside a pill keeps it');
  ed.dispatch(ed.state.update({ changes: { from: 3, insert: 'x' } }));
  assert.deepEqual(pills(), [[2, 11, '@x甲']], 'an edit inside the token shows the new label');

  // Backspace / Delete take a pill whole (atomic ranges; the commands only honor them on an EditorView).
  const view = commandView(ed);
  ed.dispatch(ed.state.update({ selection: { anchor: 11 } }));
  assert.ok(deleteCharBackward(view));
  assert.equal(show(ed), '看下|  和 [乙](#e2) ![图](#s3)');
  assert.deepEqual(pills(), []);
  undo(ed);
  ed.dispatch(ed.state.update({ selection: { anchor: 2 } }));
  assert.ok(deleteCharForward(view));
  assert.equal(show(ed), '看下|  和 [乙](#e2) ![图](#s3)');

  const open = '先看 [不要删  [任务](#s7)';
  ed.dispatch(ed.state.update({ changes: { from: 0, to: ed.state.doc.length, insert: open }, selection: { anchor: open.length } }));
  assert.deepEqual(pills(), [[9, 18, '@任务']], 'an unclosed [ before the token stays text');
  assert.ok(deleteCharBackward(view));
  assert.equal(show(ed), '先看 [不要删  |');
});

// The atomicRanges facet consults the quote view plugin, even on a line without a quote.
function commandView(ed) {
  return Object.create(EditorView.prototype, {
    state: { get: () => ed.state }, dispatch: { value: tr => ed.dispatch(tr) },
    visibleRanges: { get: () => [{ from: 0, to: ed.state.doc.length }] },
    plugin: { value(plugin) { return plugin.create(this); } },
  });
}

test('quote preview leaves Markdown intact and skips fences, nested markers and folded ranges', () => {
  const doc = '>=300 ms\n>100\n\n> 正文\n>\n> > inner\n\n```\n> code\n```\n\n> 后文';
  const { state } = editor(doc);
  const markers = (ranges) => {
    const out = [];
    quoteDecorations(state, ranges).between(0, doc.length, (a, b) => { if (a < b) out.push(doc.slice(a, b)); });
    return out;
  };
  assert.deepEqual(markers([{ from: 0, to: doc.length }]), ['> ', '>', '> ', '> ']);
  assert.deepEqual(markers([{ from: doc.lastIndexOf('>'), to: doc.length }]), ['> ']);
  assert.equal(state.doc.toString(), doc);
  const ed = editor('> |正文');
  assert.ok(deleteCharBackward(commandView(ed)));
  assert.equal(show(ed), '|正文');
  assert.ok(undo(ed));
  assert.equal(show(ed), '> |正文');
});
