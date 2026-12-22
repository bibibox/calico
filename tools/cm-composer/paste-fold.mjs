// A big text paste collapses into a label. The text itself stays in the doc, so
// copy and send see all of it; the fold lives in the EditorState (per pane).
import { invertedEffects, isolateHistory } from '@codemirror/commands';
import { EditorState, Facet, StateEffect, StateField } from '@codemirror/state';
import { Decoration, EditorView, WidgetType } from '@codemirror/view';

export const FOLD_LINES = 10, FOLD_CHARS = 1000;

const defaultLabel = ({ lines, chars }) =>
  lines >= FOLD_LINES ? `[Pasted ${lines} lines]` : `[Pasted ${chars} chars]`;

/** Label text for a fold, e.g. pasteLabel.of(({ lines, chars }) => `[已粘贴 ${lines} 行]`). */
export const pasteLabel = Facet.define({ combine: v => v[0] || defaultLabel });

function measure(text) {
  return { lines: text.lines - (text.line(text.lines).length ? 0 : 1), chars: text.length };
}

const foldEffect = StateEffect.define({
  map: ({ from, to }, m) => {
    from = m.mapPos(from, 1);
    to = m.mapPos(to, -1);
    return from < to ? { from, to } : undefined;
  },
});
const unfoldEffect = StateEffect.define({ map: ({ from, to }, m) => ({ from: m.mapPos(from), to: m.mapPos(to) }) });

class PasteWidget extends WidgetType {
  constructor(label) {
    super();
    this.label = label;
  }
  eq(other) {
    return other.label === this.label;
  }
  toDOM(view) {
    const el = document.createElement('span');
    el.className = 'cm-paste-fold';
    el.textContent = this.label;
    el.addEventListener('mousedown', e => {
      e.preventDefault();
      const pos = view.posAtDOM(el);
      view.state.field(pasteFolds).between(pos, pos, (from, to) => {
        if (from === pos) view.dispatch({ effects: unfoldEffect.of({ from, to }), selection: { anchor: from } });
      });
      view.focus();
    });
    return el;
  }
}

function fold(state, { from, to }) {
  const label = state.facet(pasteLabel)(measure(state.doc.slice(from, to)));
  return Decoration.replace({ widget: new PasteWidget(label) }).range(from, to);
}

// A change reaching inside a fold (not mere typing at its edges) dissolves it.
export function touches(changes, from, to) {
  let hit = false;
  changes.iterChangedRanges((a, b) => { if (a < to && b > from) hit = true; });
  return hit;
}

export const pasteFolds = StateField.define({
  create: () => Decoration.none,
  update(set, tr) {
    if (tr.docChanged) set = set.update({ filter: (f, t) => !touches(tr.changes, f, t) }).map(tr.changes);
    const add = [];
    for (const e of tr.effects) {
      if (e.is(foldEffect)) add.push(e.value);
      else if (e.is(unfoldEffect)) set = set.update({ filter: (f, t) => f !== e.value.from || t !== e.value.to });
    }
    if (tr.isUserEvent('input.paste')) {
      tr.changes.iterChanges((fa, ta, from, to, text) => {
        const { lines, chars } = measure(text);
        if (lines >= FOLD_LINES || chars >= FOLD_CHARS) add.push({ from, to });
      });
    }
    return add.length ? set.update({ add: add.map(r => fold(tr.state, r)), sort: true }) : set;
  },
  provide: f => [EditorView.decorations.from(f), EditorView.atomicRanges.of(view => view.state.field(f))],
});

// Folds (in tr.startState) that tr's changes dissolve.
function swallowed(tr) {
  const out = [];
  if (tr.docChanged) {
    tr.startState.field(pasteFolds).between(0, tr.startState.doc.length, (from, to) => {
      if (touches(tr.changes, from, to)) out.push({ from, to });
    });
  }
  return out;
}

export const pasteFold = [
  pasteFolds,
  // Undoing (or redoing) an edit that swallowed a fold brings the fold back with its text.
  invertedEffects.of(tr => swallowed(tr).map(r => foldEffect.of(r))),
  // ...and that edit is its own undo step, never merged with the paste or typing around it.
  EditorState.transactionExtender.of(tr => (swallowed(tr).length ? { annotations: isolateHistory.of('full') } : null)),
];

/** Unfold the pasted blocks touching the selection (keyboard path; clicking a label does the same). */
export function expandPaste(view) {
  const { from, to } = view.state.selection.main, effects = [];
  view.state.field(pasteFolds).between(from, to, (f, t) => { effects.push(unfoldEffect.of({ from: f, to: t })); });
  if (!effects.length) return false;
  view.dispatch(view.state.update({ effects }));
  return true;
}
