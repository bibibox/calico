// Keep the Markdown in the document. Only the leading marker is atomic, so
// typing, copying, Backspace and Markdown continuation still work in the quote.
import { syntaxTree } from '@codemirror/language';
import { Decoration, EditorView, ViewPlugin } from '@codemirror/view';

const line = Decoration.line({ class: 'cm-quote' });
const marker = Decoration.replace({});

export function quoteDecorations(state, ranges) {
  const out = [];
  const tree = syntaxTree(state);
  for (const { from, to } of ranges) {
    tree.iterate({ from, to, enter(node) {
      if (node.name !== 'QuoteMark' || node.from < from || node.from >= to) return;
      const row = state.doc.lineAt(node.from);
      if (row.from !== node.from || !/^>(?:[ \t]|$)/.test(row.text)) return;
      const end = node.to + (row.length > 1 ? 1 : 0);
      out.push(line.range(row.from));
      if (end <= to) out.push(marker.range(row.from, end));
    } });
  }
  return Decoration.set(out);
}

export const quotes = ViewPlugin.define(view => ({
  decorations: quoteDecorations(view.state, view.visibleRanges),
  update(u) {
    if (u.docChanged || u.viewportChanged || syntaxTree(u.startState) !== syntaxTree(u.state))
      this.decorations = quoteDecorations(u.state, u.view.visibleRanges);
  },
}), {
  decorations: p => p.decorations,
  provide: plugin => EditorView.atomicRanges.of(view => view.plugin(plugin)?.decorations ?? Decoration.none),
});
