// node --test — the composer wiring (composerEditor + bindComposer and the @ pick from web/js/20-input-menus-boot.js,
// paneSuggester from 12b-agent-chat-stream.js) over real EditorStates; only the EditorView is faked, Node has no DOM.
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { redo, undo } from '@codemirror/commands';
import { EditorState, Transaction } from '@codemirror/state';
import { citePills, extensions, insertNewline, pasteFolds, prepend } from './entry.mjs';

const read = f => readFileSync(new URL('../../web/js/' + f, import.meta.url), 'utf8');
const src = read('19b-reply-notes.js') + read('19-markdown-visuals.js') + read('20-input-menus-boot.js') + read('12b-agent-chat-stream.js');
const fn = name => {
  const i = Math.max(src.indexOf(`\n  function ${name}(`), src.indexOf(`\n  async function ${name}(`)), j = src.indexOf('\n  }\n', i);
  assert.ok(i >= 0 && j > i, name);
  return src.slice(i, j + 4);
};

class El extends EventTarget {
  #hidden = false; value = ''; placeholder = ''; selectionStart = 0; selectionEnd = 0; readOnly = false; disabled = false; id = 'input';
  setSelectionRange(a, b) { this.selectionStart = a; this.selectionEnd = b; }
  get hidden() { return this.#hidden; }
  set hidden(v) { this.#hidden = v; if (v && document.activeElement === this) { document.activeElement = null; this.dispatchEvent(new Event('blur')); } } // there and then, as in Chrome
  setAttribute(k, v) { (this.attrs ||= {})[k] = String(v); }
  getAttribute(k) { return this.attrs?.[k] ?? null; }
  removeAttribute(k) { delete this.attrs?.[k]; }
  after(n) { this.next = n; }
  focus() { document.activeElement = this; }
}
const document = { activeElement: null, createElement: () => new El() };

// CalicoCM.mount with a stand-in view: real states, history and commands.
let cm;
function mount(host, opts) {
  const exts = extensions({ ...opts, placeholder: '' });
  const createState = (doc = '', anchor = doc.length, head = anchor) => EditorState.create({ doc, selection: { anchor, head }, extensions: exts });
  let state = createState();
  const view = {
    get state() { return state; },
    dispatch(x) {
      const tr = x instanceof Transaction ? x : state.update(x);
      state = tr.state;
      if (tr.docChanged) opts.onChange(view);
    },
    hasFocus: false,
    contentDOM: new El(),
  };
  return (cm = { view, createState, swap: s => { const p = state; state = s; return p; }, getText: () => state.doc.toString(), focus() {} });
}

const panes = { a: {}, b: {}, sh: { shell: true } };
let hub = null; // the pending POST /api/super/ref: { body, res }
const stubs = {
  syncSuperCiteSuggest() {}, renderReplyNotes() {}, editReplyNote: (note, rect, save) => save(note, false),
  mountFeed() {}, feedTyped() {}, playFeed() {}, // 05e's: the send button's fish and cat
  CalicoCM: { mount, insertNewline, prepend }, document, Event, MutationObserver: class { observe() {} },
  isCoarsePrimary: () => true, tx: (k, zh, v) => zh.replace(/\{(\w+)\}/g, (m, n) => v[n]), hasDragFiles: () => false,
  find: id => panes[id], isCalicoOwned: () => false, $: () => null, prefs: { sendKey: () => 'enter' }, canonSid: k => k,
  isIMEComposing: () => false, isPostCompositionSafariEnter: () => false,
  insertPastedText: () => false, markdownNewlineEdit: () => null, toast: msg => toasts.push(msg), resetCompositionGuard() {}, seedUploadedThumbs() {}, grow() {},
  withFiles: (files, text) => uploads.then(() => text), // files still uploading: until the test lets them through
  // 19's pills (links, as in a message), 11a's link format, the hub.
  renderRefPill: (label, target) => `<a class="cite-pill is-session" href="${target}" data-ref="${target.slice(1)}" title="回到这个会话">@${label}</a>`,
  renderInlineCitePill: (label, id) => `<a class="cite-pill" href="#${id}" data-goto="${id}" title="t" aria-label="a">↗${label}</a>`,
  isRefTarget: t => /^#[swm]\d+$/.test(t) || t.startsWith('#/s/'), sanitizeCiteLabel: s => s, clipCiteLabel: s => s,
  SESSION_REF_TARGET_RE: /^\/s\/([a-z0-9][a-z0-9_-]{0,31})\/([A-Za-z0-9][\w.:-]{0,127})(?:@([a-z0-9][a-z0-9-]{0,63}))?(?:\?cwd=([~\w./-]{1,240}))?$/,
  api: (path, opts) => new Promise(res => { if (path === 'outcome') told.push(opts.body.outcome); else hub = { path, body: opts.body, res }; }),
  // 12b's: a local agent pane that takes suggestions.
  actsOf: o => o?.actions || { suggest: true }, paneURL: (id, p) => (p.endsWith('outcome') ? 'outcome' : p), paneEchoes: new Map(),
};
stubs.bundle = null; // loadLazyScriptBundle's file, for the test that waits for it
stubs.setTimeout = (f, ms) => setTimeout(f, ms > 1000 ? 5 : ms);
const told = [], toasts = [];
let uploads = Promise.resolve();
const make = new Function(...Object.keys(stubs), `
  let view = "pane", current = "";
  const isShell = () => !!find(current)?.shell;
  const lateComposers = [];
  var composerEditorsAsked = false;
  const loadLazyScriptBundle = (name, got) => bundle(name).then((lib) => { CalicoCM = lib; return got(); });
  const paneSuggs = new Map();
  ${['replyNotesMessage', 'composerEditor', 'loadComposerEditors', 'composerCitePill', 'inputHasFocus', 'trackIME', 'bindComposer', 'insertCiteTokenIntoValue', 'extractSessionCiteTrigger',
    'applySuperInputCiteValue', 'syncSuperInputCiteValue', 'sessionRefId', 'sessionCiteText', 'sessionLinks', 'withSessionIDs',
    'measureMdIndent', 'listItemContentIndent', 'isMarkdownFenceInfo', 'matchNestedFenceOpen', 'scanFencedBlockEnd', 'stripFencedBlocks',
    'doneTurn', 'paneRun', 'paneSuggester', 'suggButton', 'clearPaneSuggestion'].map(fn).join('')}
  return {
    composerEditor, bindComposer, insertCiteTokenIntoValue, extractSessionCiteTrigger, applySuperInputCiteValue, withSessionIDs, paneSuggester,
    go: (id) => { current = id; },
    loadComposerEditors,
    // #input's, as 20 mounts it: an agent's pane, not a shell's.
    paneEditor: (ta) => composerEditor(ta, { want: () => { const v = view === "pane" && find(current); return !!v && !isShell() && !isCalicoOwned(v); } }),
  };
`);
// Every listener kept, as on a real form; fire runs them all and gives back the first one's result (bindComposer's submit).
const mkForm = () => ({ h: {}, _files: [], addEventListener(t, f) { (this.h[t] ||= []).push(f); },
  fire(t) { return this.h[t].map(f => f({ preventDefault() {} }))[0]; }, requestSubmit() { this.submitted = true; return this.fire('submit'); } });

// agent: sends go to an agent, its session links resolved first (as the pane's and new chat's do).
function setup({ agent = false } = {}) {
  const env = make(...Object.values(stubs));
  const ta = new El();
  const form = mkForm();
  const ed = env.paneEditor(ta);
  let cur = '', pending = null, sent = [];
  const raw = text => new Promise((resolve, reject) => { sent.push(text); pending = { resolve, reject }; });
  const send = agent ? text => env.withSessionIDs(text, raw, 'new') : raw;
  const comp = env.bindComposer(form, ed, send, null, { allowEmpty: () => true, scope: () => cur, beforeSend: () => cur, grow() {} });
  const go = id => { cur = id; env.go(id); comp.syncScope(); };
  const submit = () => form.fire('submit');
  const settle = async (ok, p) => { ok ? pending.resolve() : pending.reject(new Error('down')); await p; };
  const type = text => cm.view.dispatch({ changes: { from: cm.view.state.selection.main.head, insert: text }, selection: { anchor: cm.view.state.selection.main.head + text.length }, userEvent: 'input.type' });
  const folds = () => cm.view.state.field(pasteFolds).size;
  return { env, ed, ta, form, comp, go, submit, settle, type, folds, sent };
}

test('each pane keeps its own editor state, folds and undo included', () => {
  const { ed, ta, go, type, folds } = setup();
  go('a');
  assert.deepEqual([ta.hidden, ta.next.hidden], [true, false]);
  ed.insertText('甲\n'.repeat(12));
  assert.equal(folds(), 1);
  go('b');
  assert.equal(ed.value, '');
  type('hello');
  go('a');
  assert.equal(ed.value, '甲\n'.repeat(12));
  assert.equal(folds(), 1);
  assert.ok(undo(cm.view));
  assert.equal(ed.value, '');
  go('b');
  assert.equal(ed.value, 'hello');
});

test('a sent draft leaves no undo; a failed one returns ahead of newer input, on or off screen', async () => {
  const { ed, go, submit, settle, type, sent } = setup();
  go('a');
  type('one');
  let p = submit();
  assert.equal(ed.value, '');
  await settle(true, p);
  assert.deepEqual(sent, ['one']);
  assert.equal(undo(cm.view), false);

  type('two');
  p = submit();
  type('later');
  await settle(false, p);
  assert.equal(ed.value, 'two\nlater');
  assert.ok(undo(cm.view)); // only the typing since: the restored draft stays
  assert.equal(ed.value, 'two\n');

  go('b');
  type('three');
  p = submit();
  type('new');
  go('a');
  await settle(false, p);
  go('b');
  assert.equal(ed.value, 'three\nnew');
});

test('a plain textarea gets a failed send back by value, never via Element.prepend', async () => {
  const env = make(...Object.values(stubs));
  const ta = Object.assign(new El(), { prepend() { throw new Error('Element.prepend'); } });
  const form = mkForm();
  let cur = 'a', fail;
  const comp = env.bindComposer(form, ta, () => new Promise((_, reject) => { fail = reject; }), null, { scope: () => cur, grow() {} });
  const submit = () => form.fire('submit');
  ta.value = 'x';
  let p = submit();
  ta.value = 'y';
  fail(new Error('down'));
  await p;
  assert.equal(ta.value, 'x\ny');
  ta.value = 'z';
  p = submit();
  cur = 'b';
  comp.syncScope();
  fail(new Error('down'));
  await p;
  cur = 'a';
  comp.syncScope();
  assert.equal(ta.value, 'z');
});

test('shells use the textarea, and a draft follows the pane between the two', () => {
  const { ed, ta, go, type } = setup();
  go('a');
  type('draft');
  panes.a.shell = true;
  ed.syncMode();
  assert.equal(ta.hidden, false);
  assert.equal(ta.value, 'draft');
  delete panes.a.shell;
  ed.syncMode();
  assert.equal(ta.hidden, true);
  assert.equal(ed.value, 'draft');
  go('sh');
  assert.equal(ta.hidden, false);
  assert.equal(ed.value, '');
});

test('Shift+Enter runs the Markdown newline; Enter sends', () => {
  const { ed, form, go, type } = setup();
  go('a');
  type('1. a');
  const enter = (mods = {}) => {
    const e = Object.assign(new Event('keydown', { cancelable: true }), { key: 'Enter' }, mods);
    ed.dispatchEvent(e);
    return e.defaultPrevented;
  };
  assert.ok(enter({ shiftKey: true }));
  assert.equal(ed.value, '1. a\n2. ');
  assert.equal(form.submitted, undefined);
  assert.ok(enter());
  assert.equal(form.submitted, true);
});

const pillsOf = () => {
  const out = [];
  for (const it = cm.view.state.field(citePills).iter(); it.value; it.next()) out.push(cm.view.state.doc.sliceString(it.from, it.to) + ' ' + it.value.spec.widget.html);
  return out;
};
const keydown = (ed, mods = {}) => {
  const e = Object.assign(new Event('keydown', { cancelable: true }), { key: 'Enter' }, mods);
  ed.dispatchEvent(e);
  return e.defaultPrevented;
};
const tick = () => new Promise(r => setImmediate(r));

test('the main composer edits in CodeMirror: pills over its cites, list newline, the text sent as typed', async () => {
  const env = make(...Object.values(stubs));
  const ta = Object.assign(new El(), { id: 'super-input' });
  const ed = env.composerEditor(ta), form = mkForm(), sent = [], drafts = [];
  let fail = null;
  env.bindComposer(form, ed, text => { sent.push(text); return fail ? Promise.reject(fail) : Promise.resolve(); }, null,
    { keepFocusOnSend: true, onDraftChange: v => drafts.push(v) });
  assert.deepEqual([ta.hidden, ta.next.hidden], [true, false], 'on from the start, no scope needed');
  const text = '看 [周四冻结](#e12) 和 [甲](#s7) [图](#x1)\n1. 内容';
  ed.value = text;
  assert.deepEqual(pillsOf(), ['[周四冻结](#e12) <a class="cite-pill">↗周四冻结</a>', '[甲](#s7) <a class="cite-pill is-session">@甲</a>'],
    'message and session cites, nothing else; pills to look at, with nothing to follow');
  ed.setSelectionRange(text.length - 2, text.length - 2); // "1. |内容"
  assert.ok(keydown(ed, { shiftKey: true }));
  assert.equal(ed.value, text.replace('1. 内容', '1. \n2. 内容'));
  assert.equal(drafts.at(-1), ed.value, 'typing keeps the draft');
  const typed = ed.value;
  assert.ok(keydown(ed));
  await tick();
  assert.deepEqual([sent, ed.value, drafts.at(-1)], [[typed], '', ''], 'sends the doc text, tokens and all');
  assert.equal(undo(cm.view), false);
  fail = new Error('down');
  ed.value = 'again';
  await form.fire('submit');
  assert.equal(ed.value, 'again', 'a failed send comes back');
});

test("the editor's accessible name is the textarea's placeholder, as it changes", () => {
  const { ed, ta } = setup();
  ta.placeholder = '给 agent 发消息…';
  const named = make(...Object.values(stubs)).paneEditor(ta);
  assert.equal(cm.view.contentDOM.attrs['aria-label'], '给 agent 发消息…');
  named.placeholder = 'Message the agent…';
  assert.deepEqual([ta.placeholder, cm.view.contentDOM.attrs['aria-label']], ['Message the agent…', 'Message the agent…']);
  assert.ok(ed);
});

test('an agent composer shows the same references on touch and sends one hint per session', () => {
  const { env, go, ed } = setup();
  go('a');
  ed.value = '[会话](#s7) [消息](#e9) [任务](#w4) [定时](#m2)';
  assert.equal(pillsOf().length, 4);
  assert.ok(pillsOf().every(p => !/href|data-ref|data-goto/.test(p)));
  const send = text => env.withSessionIDs(text, t => t, 'new');
  const sent = send(ed.value);
  assert.equal(sent, ed.value.replace('(#s7)', '(#s7)（可用 `calico session show s7` 读取）'));
  assert.equal(send(sent), sent);
  const code = '`[示例](#s7)`\n```md\n[示例](#s7)\n[旧](#/s/codex/log)\n```\n';
  ed.value = code + '[会话](#s7)';
  assert.equal(pillsOf().length, 1, 'code samples remain literal');
  assert.equal(send(ed.value), code + '[会话](#s7)（可用 `calico session show s7` 读取）');
});

test('session links resolve only for an agent of this Hub; a shell, a linked Hub or a row gone get the text as written', async () => {
  const { env } = setup();
  const text = 'echo "[log](#/s/claude/abc)"', got = [];
  hub = null;
  for (const to of [{ actions: {} }, { hub: 'peer', actions: { send: 'prompt' } }, null]) env.withSessionIDs(text, t => got.push(t), to);
  assert.deepEqual([got, hub], [[text, text, text], null], 'sent at once, as typed, nothing asked');
  got.length = 0;
  const p = env.withSessionIDs(text, t => got.push(t), { actions: { send: 'prompt' } });
  assert.equal(hub.body.session, 'abc');
  hub.res({ id: 's9' });
  await p;
  assert.equal(got[0], 'echo "[log](#s9)（可用 `calico session show s9` 读取）"');
});

test('a draft gone while its files upload sends nothing, and lets its files go', async () => {
  const env = make(...Object.values(stubs)), ta = new El(), form = mkForm();
  let gone = false, upload, revoked = null;
  uploads = new Promise(r => { upload = r; });
  Object.assign(form, { _takeFiles: () => [{ name: 'a.png' }], _revokeFiles: f => { revoked = f; } });
  const sent = [];
  env.bindComposer(form, ta, text => sent.push(text), null, { gone: () => gone, grow() {} });
  ta.value = '带附件';
  const p = form.fire('submit');
  gone = true;
  upload();
  await p;
  uploads = Promise.resolve();
  assert.deepEqual([sent, revoked?.length], [[], 1]);
});

test("a send whose draft is gone holds no newer draft's, and lets go only of its own", async () => {
  const env = make(...Object.values(stubs)), ta = new El(), form = mkForm();
  const ctxs = [], gone = new Set(), out = [], sent = [];
  const comp = env.bindComposer(form, ta, text => { sent.push(text); return new Promise(r => out.push(r)); }, null,
    { beforeSend: () => { const c = {}; ctxs.push(c); return c; }, gone: c => gone.has(c), grow() {} });
  ta.value = '旧的';
  form.fire('submit');
  ta.value = '新的';
  form.fire('submit');
  assert.deepEqual(sent, ['旧的'], 'while it is out, its draft sends nothing more');
  gone.add(ctxs[0]); // signed out meanwhile, a new draft on its key
  assert.equal(comp.isSending(), false, "a gone draft's send holds nobody");
  form.fire('submit');
  assert.deepEqual(sent, ['旧的', '新的']);
  out[0]();
  await tick();
  assert.equal(comp.isSending(), true, 'the old one ending lets go of its own lock only');
  out[1]();
  await tick();
  assert.equal(comp.isSending(), false);
});

test("a failed send goes back into its draft, unless the draft it was written in is gone", async () => {
  for (const gone of [false, true]) {
    const env = make(...Object.values(stubs)), ta = new El(), form = mkForm();
    env.bindComposer(form, ta, () => Promise.reject(new Error('down')), null, { gone: () => gone, grow() {} });
    ta.value = '写好的';
    await form.fire('submit');
    assert.equal(ta.value, gone ? '' : '写好的');
  }
});

test('pasted CRLF text lands with the caret after it', () => {
  const { ed, go } = setup();
  go('a');
  ed.insertText('first\r\nsecond');
  assert.deepEqual([ed.value, ed.selectionStart], ['first\nsecond', 12]);
});

test('an @ pick goes in as an edit by its link; sent to an agent, each link goes by hub ID and how to read it', async () => {
  const item = { target: '/s/codex/019b-desk@mac2?cwd=~/website', label: 'GPU 整理' };
  const long = `[GPU 整理](#${item.target})`;
  const { env, ed, go, type, folds, submit, settle, sent } = setup({ agent: true });
  go('a');
  ed.insertText('甲\n'.repeat(12));
  type('看下 @GP');
  const trig = env.extractSessionCiteTrigger(ed.value, ed.selectionStart);
  env.applySuperInputCiteValue(ed, env.insertCiteTokenIntoValue(ed.value, trig.start, trig.end, item.label, item.target, { fromHashTrigger: true }));
  const draft = '甲\n'.repeat(12) + '看下 ' + long + ' ';
  assert.deepEqual([ed.value, folds(), pillsOf()], [draft, 1, [long + ' <a class="cite-pill is-session">@GPU 整理</a>']], 'the link, as a pill; the fold stays');
  assert.ok(undo(cm.view), 'an edit: the undo history stays');
  assert.ok(redo(cm.view));
  assert.equal(ed.value, draft);
  hub = null;
  const p = submit();
  assert.deepEqual([hub.path, hub.body], ['/api/super/ref', { kind: 'codex', session: '019b-desk', machine: 'mac2', cwd: '~/website', title: 'GPU 整理' }]);
  assert.equal(ed.value, '', 'the box is free while it resolves');
  hub.res({ id: 's7' });
  await tick();
  assert.deepEqual(sent, ['甲\n'.repeat(12) + '看下 [GPU 整理](#s7)（可用 `calico session show s7` 读取） ']);
  await settle(true, p);
  type(long);
  const q = submit();
  hub.res({});
  await q;
  assert.deepEqual([sent.length, ed.value, toasts.at(-1)], [1, long, '没能取得引用会话的编号，消息没有发出'], 'no ID: the draft stays, unsent');
});

test('in the editor, the next-line suggestion follows the box: a draft or IME hides it, empty brings it, a send sets it aside', async () => {
  const { env, ed, form, go, type, settle } = setup();
  go('a');
  const s = env.paneSuggester(ed, 'a', () => true);
  const turn = n => [{ kind: 'user', turn_id: 't' + n }, { kind: 'assistant', turn_id: 't' + n, text: '好了', started_at: n }];
  const clear = () => cm.view.dispatch({ changes: { from: 0, to: cm.view.state.doc.length }, userEvent: 'delete' });
  const answer = async text => { hub.res({ text, req: 7 }); await tick(); };
  told.length = 0;
  s({ status: 'idle' });
  type('草稿');
  hub = null;
  s.turn(turn(1));
  assert.equal(hub, null, 'a turn ending on a draft asks nothing yet');
  clear();
  assert.equal(hub?.path, 'suggestion', 'the box emptied, it asks');
  ed.dispatchEvent(new Event('compositionstart'));
  await answer('再跑一遍测试');
  assert.equal(ed.placeholder, '', 'an answer landing during IME waits');
  ed.dispatchEvent(new Event('compositionend'));
  assert.equal(ed.placeholder, '再跑一遍测试');
  type('x');
  assert.equal(ed.placeholder, '', 'typing hides it');
  clear();
  assert.equal(ed.placeholder, '再跑一遍测试', 'an emptied editor shows it again');
  type('y');
  clear();
  s({ status: 'blocked' });
  s({ status: 'idle' });
  s({ status: 'blocked' });
  s({ status: 'idle' });
  assert.deepEqual(told, ['draft', 'typed', 'shown', 'blocked'], 'each outcome once, however often');
  form._files = [{ uploading: true }];
  await form.fire('submit');
  assert.equal(ed.placeholder, '再跑一遍测试', 'a send refused (uploads pending) keeps it');
  form._files = [];
  form.fire('submit');
  assert.equal(ed.placeholder, '', 'a send taken (no text) sets it aside');
  type('z');
  clear();
  assert.equal(ed.placeholder, '', 'for that turn');
  await settle(true, Promise.resolve());
  s.turn(turn(2));
  await answer('看看日志');
  assert.equal(ed.placeholder, '看看日志');
  form._sendText('好');
  type('z');
  clear();
  assert.equal(ed.placeholder, '', "an ask card's option sent from the box sets it aside too");
  await settle(true, Promise.resolve());
  type('先发出去');
  hub = null;
  s.turn(turn(3));
  form.fire('submit');
  type('q');
  clear();
  assert.equal(hub, null, 'a turn that ended on a draft since sent is never asked');
});

test('an ask card option goes through the composer; the draft stays as it was, files and undo included', async () => {
  const { ed, form, go, type, folds, settle, sent } = setup();
  Object.assign(form, { _takeFiles() { return this._files.splice(0); }, _restoreFiles(l) { this._files.unshift(...l); } });
  go('a');
  ed.insertText('甲\n'.repeat(12));
  type('写到一半');
  form._files.push('a.png');
  const draft = ed.value;
  form._sendText('选项一');
  assert.deepEqual([sent, ed.value, form._files, folds()], [['选项一'], draft, ['a.png'], 1], 'sent alone; the draft, its fold and file stay');
  assert.ok(undo(cm.view), 'its undo history too');
  assert.ok(redo(cm.view));
  assert.equal(ed.value, draft);
  form._sendText('选项二');
  assert.deepEqual([sent, ed.value], [['选项一'], '选项二\n' + draft], 'still sending: the option waits in front of the draft');
  await settle(true, Promise.resolve());
});

test("the new chat's cite list fits the room it opens into and keeps its active item in view", () => {
  const place = new Function('$', 'citeSuggestState', 'isSuperCiteSuggestOpen', 'addEventListener', fn('placeCiteSuggest') + 'return placeCiteSuggest;');
  const act = { offsetTop: 145, offsetHeight: 34 };
  const pop = { scrollTop: 0, clientHeight: 292, props: {}, querySelector: () => act,
    style: { setProperty: (k, v) => { pop.props[k] = v; pop.clientHeight = parseFloat(v); }, removeProperty: k => { delete pop.props[k]; } } };
  const wrap = { previousElementSibling: null, below: false, classList: { toggle: (c, on) => { wrap.below = on; } } };
  let page = { top: 0, bottom: 200 }, box = { top: 56, bottom: 119 };
  const cbox = { getBoundingClientRect: () => box, after: w => { w.previousElementSibling = cbox; }, before: w => { w.previousElementSibling = null; } };
  const nc = { getBoundingClientRect: () => page, addEventListener() {} };
  const form = { closest: s => (s === '.nc-body' ? nc : null), querySelector: s => (s === '.cbox' ? cbox : null) };
  const placeIn = place(s => (s === '#cite-suggest' ? pop : wrap), { input: { _cite: { form } } }, () => true, () => {});
  // 40px above, 65px below: below, no taller than the 65px there.
  placeIn();
  assert.deepEqual([wrap.below, wrap.previousElementSibling === cbox, pop.props['--cite-room'], pop.scrollTop], [true, true, '65px', 114]);
  // Room above again, shrunk to 129px with item 5 (145–179px) active: the list scrolls to keep it in view.
  page = { top: 0, bottom: 400 }; box = { top: 145, bottom: 200 }; pop.scrollTop = 0;
  placeIn();
  assert.deepEqual([wrap.below, pop.props['--cite-room'], pop.scrollTop], [false, '129px', 50]);
});

test('reply comments travel with the draft, stay out of card answers, and return intact on rejection', async () => {
  const { ed, form, comp, go, submit, settle, type, sent } = setup();
  go('a');
  const first = { quote: '原文\n\n> next', body: '修改这里' }, later = { quote: '另一段', body: '也改这里' };
  comp.comment(first);
  assert.equal(comp.hasDraft('a'), true);
  assert.deepEqual(sent, []);
  form._sendText('同意');
  assert.deepEqual(sent, ['同意']);
  await settle(true);
  type('一起处理');
  const p = submit();
  assert.equal(sent[1], '> 原文\n>\n> \\> next\n\n修改这里\n\n一起处理');
  assert.deepEqual(comp.notes(), []);
  comp.comment(later);
  go('b');
  type('独立草稿');
  await settle(false, p);
  assert.equal(ed.value, '独立草稿');
  assert.deepEqual(comp.notes(), []);
  go('a');
  assert.deepEqual(comp.notes(), [first, later]);
  assert.equal(ed.value, '一起处理');
  ed.value = '';
  await settle(true, submit());
  assert.equal(sent[2], '> 原文\n>\n> \\> next\n\n修改这里\n\n> 另一段\n\n也改这里');
  assert.equal(comp.hasDraft('a'), false);
});

test('a composer is a textarea till CodeMirror comes, which takes its text over once nothing is being typed into it', async () => {
  globalThis.HTMLTextAreaElement = El;
  const wait = ms => new Promise(r => setTimeout(r, ms));
  try {
    for (const [touch, busy, over] of [[false, 'compositionstart', 'compositionend'], [true, 'focus', 'blur']]) {
      let asked = 0;
      const bundle = async name => { assert.equal(name, 'vendor/cm-composer.js'); if (++asked === 1) throw new Error('offline'); return stubs.CalicoCM; };
      const env = make(...Object.values({ ...stubs, CalicoCM: undefined, isCoarsePrimary: () => touch, bundle }));
      const mkEd = () => {
        const ta = new El(), ed = env.composerEditor(ta), seen = [];
        for (const type of ['input', 'blur']) ta.addEventListener(type, () => seen.push(type + ':' + ed.value));
        return { ta, ed, seen };
      };
      const idle = mkEd(), typing = mkEd();
      assert.deepEqual([idle.ed.editor, idle.ed.wanted, idle.ta.hidden, idle.ta.next.hidden], [false, true, false, true]);
      idle.ed.value = '看 [冻结](#e12)';
      idle.ed.setSelectionRange(1, 1);
      idle.ed.setAttribute('aria-description', '按 Tab 填入');
      typing.ta.value = 'ni';
      document.activeElement = touch ? typing.ta : idle.ta;
      typing.ta.dispatchEvent(new Event(busy));

      // With neither box there, even for a moment, the chat above is laid out taller and loses its bottom.
      for (const [el, other] of [[idle.ta, idle.ta.next], [idle.ta.next, idle.ta]]) el.addEventListener('blur', () => assert.ok(!other.hidden, 'no box at all'));
      env.loadComposerEditors();
      env.loadComposerEditors();
      await wait(40);
      assert.equal(asked, 2, 'asked for once, and again after it failed');
      assert.deepEqual([idle.ed.editor, idle.ta.hidden, idle.ta.next.hidden, idle.ta.value], [true, true, false, '']);
      assert.deepEqual([idle.ed.value, idle.ed.selectionStart], ['看 [冻结](#e12)', 1], 'text and caret go along');
      assert.deepEqual(idle.seen, touch ? [] : ['blur:看 [冻结](#e12)'], 'no edit, and never empty to who listens');
      assert.equal(typing.ed.editor, false, 'left alone while it is typed into');

      typing.ta.value = '你';
      typing.ta.setSelectionRange(1, 1);
      document.activeElement = null;
      typing.ta.dispatchEvent(new Event(over));
      await wait(200);
      assert.deepEqual([typing.ed.editor, typing.ed.value], [true, '你']);
    }
    // What describes the box to assistive tech goes along too.
    const env = make(...Object.values({ ...stubs, CalicoCM: undefined, bundle: async () => stubs.CalicoCM })), ta = new El(), ed = env.composerEditor(ta);
    ed.setAttribute('aria-description', '按 Tab 填入');
    env.loadComposerEditors();
    await wait(10);
    assert.equal(cm.view.contentDOM.getAttribute('aria-description'), '按 Tab 填入');
    ed.removeAttribute('aria-description');
    assert.equal(cm.view.contentDOM.getAttribute('aria-description'), null);
  } finally { delete globalThis.HTMLTextAreaElement; document.activeElement = null; }
});
