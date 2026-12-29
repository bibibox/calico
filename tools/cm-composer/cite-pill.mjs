// Cite tokens show as the pill their message will have: `[label](#s456)` as `@label`. The text itself
// stays in the doc, so copy and send see all of it. A pill is atomic: the caret skips it and Backspace
// takes it whole. Which tokens become pills, and their look, is the host's:
//   citePill.of((label, target) => html)   // "" leaves the token as text
import { syntaxTree } from '@codemirror/language';
import { Facet, StateField } from '@codemirror/state';
import { Decoration, EditorView, WidgetType } from '@codemirror/view';

export const citePill = Facet.define({ combine: v => v[0] || null });

// No `[` in the label: `[draft [x](#s7)` is the text `[draft ` and the token after it.
const TOKEN = /(?<!!)\[([^[\]\n]+)\]\((#[^()\s]+)\)/g;

class PillWidget extends WidgetType {
  constructor(html) {
    super();
    this.html = html;
  }
  eq(other) {
    return other.html === this.html;
  }
  toDOM() {
    const el = document.createElement('span');
    el.className = 'cm-cite';
    el.innerHTML = this.html;
    return el;
  }
  // Clicks place the caret beside it, as on text.
  ignoreEvent() {
    return false;
  }
}

// ponytail: rescans the whole doc on each edit; scan only the changed lines if huge drafts make typing lag.
function pills(state) {
  const pill = state.facet(citePill), out = [];
  if (!pill) return Decoration.none;
  for (const m of state.doc.toString().matchAll(TOKEN)) {
    const node = syntaxTree(state).resolveInner(m.index + 1);
    if (node.name === 'InlineCode' || node.name === 'CodeText') continue;
    const html = pill(m[1], m[2]);
    if (html) out.push(Decoration.replace({ widget: new PillWidget(html) }).range(m.index, m.index + m[0].length));
  }
  return Decoration.set(out);
}

export const citePills = StateField.define({
  create: pills,
  update: (set, tr) => (tr.docChanged ? pills(tr.state) : set),
  provide: f => [EditorView.decorations.from(f), EditorView.atomicRanges.of(view => view.state.field(f))],
});
