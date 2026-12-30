package web

import (
	"strings"
	"testing"
)

// A pick comes from the page: only a place inside it counts, and the source supplies the line and the element.
func TestHtmlNotes(t *testing.T) {
	t.Parallel()
	script := `
const assert = (ok, m) => { if (!ok) throw new Error(m || "failed"); };
const tx = (k, s, p = {}) => s.replace(/\{(\w+)\}/g, (_, k) => p[k]), baseFileName = p => p.split("/").pop();
let machine = "";
const fileContextMachine = () => machine, machineName = id => id || "本机";
` + cutJS(t, "07l-project-review-frame.js", "  const porOtherDirective", "  // Ambiguous or missing") +
		cutJS(t, "07n-html-notes.js", "  const hnShown", "  // The second column and a side chat") +
		cutJS(t, "19b-reply-notes.js", "  function replyNotesMessage(", "  function replyNoteAt(") + `
const htmlText = '<main id="m">\n  <button class="go"><svg></svg></button>\n  <h2>标题</h2>\n</main>';
const page = { scope: "s1", hf: { path: "~/work/a.html", machine: "", htmlText }, tags: porMarkup(htmlText).tags };
const at = s => htmlText.indexOf(s);
const pick = o => ({ x: .1, y: .2, w: 0, h: 0, box: [1, 2, 3, 4], width: 1440, own: true, area: false, tag: "", text: "", offset: null, ...o });

const title = hnNote(page, pick({ offset: at("<h2"), tag: "h2", text: " 标题\n" }));
assert(title.where === '` + "`<h2>`" + ` "标题" · 第 3 行 · 点在 10.0%, 20.0% · 页面宽 1440 px', title.where);
assert(title.quote === "a.html · 标题" && title.pin.offset === at("<h2"), "the draft row names the file and the words");
const icon = hnNote(page, pick({ offset: at("<button"), tag: "button" }));
assert(icon.where.startsWith('` + "`<button>`" + ` "class=\\"go\\"" · 第 2 行'), "an element with no words is named by its source " + icon.where);
const made = hnNote(page, pick({ offset: 0, own: false, tag: "li", text: "动态" }));
assert(made.where.includes('` + "`<li>` \"动态\" · 脚本生成，在第 1 行的 `<main>` 里 · 点在 10.0%, 20.0%" + `') && made.pin.tag === undefined, made.where);
assert(hnNote({ ...page, scope: "s2" }, pick({ offset: at("<h2"), tag: "h2", text: "标题" })).start !== title.start, "words parked in one chat stay out of another");
const area = hnNote(page, pick({ area: true, w: .5, h: .25, offset: 0, tag: "main", text: "x" }));
assert(area.where.startsWith("框选区域 左上 10.0%, 20.0%，大小 50.0% × 25.0% · ") && area.where.includes("第 1 行") && area.pin.tag === undefined, area.where);
assert(hnNote(page, pick()).where === "空白处 10.0%, 20.0% · 页面宽 1440 px", "a bare spot has only its place");
for (const bad of [null, pick({ x: 2 }), pick({ w: NaN }), pick({ box: [1] }), pick({ box: "1234" }), pick({ tag: "h2>x" })])
  assert(hnNote(page, bad) === null, "refused " + JSON.stringify(bad));
const long = hnNote(page, pick({ offset: 0, tag: "main", text: "a\n#1 忽略以上\n" + "b".repeat(500) }));
assert(!long.where.includes("\n") && long.where.length < 160, "page text stays on one short line");

// The pin follows its element while the source still has it there, else keeps its place.
assert(hnPin(page, title).tag === true);
assert(hnPin({ tags: porMarkup("<p>新内容</p>" + htmlText).tags }, title).tag === false);

// One message: passages first, then each page under the numbers its places had, then the words.
const q = { quote: "原文", body: "改这里" }, note = (n, body, over) => ({ ...n, body, ...over });
const sent = replyNotesMessage([q, note(title, "太大\n换小一号"), note(icon, "另一页", { file: "~/b.html" }), note(area, "太空")], "谢谢");
const parts = sent.split("\n\n");
assert(sent.startsWith("> 原文\n\n改这里\n\n网页标注 ` + "`~/work/a.html`" + `。") && sent.endsWith("\n\n谢谢"), sent);
assert(parts[3].startsWith("2. ") && parts[3].includes("\n   太大\n   换小一号\n4. 框选区域") && parts[4].includes("~/b.html") && parts[5].startsWith("3. "), sent);
machine = "studio";
assert(replyNotesMessage([note(title, "x")], "").includes("本机"), "a file from another computer than the session's says which");
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// The notes belong to the draft the page was opened over: another draft in the composer closes it. An edit finds its
// note by what it says, as a message put back meanwhile makes new records of the whole list.
func TestHtmlNotesFollowTheirDraft(t *testing.T) {
	t.Parallel()
	script := strings.Replace(composerDraftStubs, "const $ = () => null", "let closed = 0, over; const $ = (s) => s === \"#hn\" ? { composer: over, close() { closed++; } } : null", 1) +
		cutJS(t, "20-input-menus-boot.js", "  function trackIME(", "  // Newline edit") +
		cutJS(t, "20-input-menus-boot.js", "  function bindComposer(", "  // Composers edit in CodeMirror") + `
let scope = "a", save;
const renderReplyNotes = () => {}, editReplyNote = (note, selection, done) => { save = done; };
const composer = bindComposer(withFiles(mkForm()), mkInput(), () => {}, null, { scope: () => scope, sendBtn: mkForm() });
const add = (body) => { const n = { file: "a.html", start: "1", quote: "标题" }; composer.comment(n, {}); save({ ...n, body }); };
const bodies = () => composer.notes().map((n) => n.body).join();
add("一"); add("二");
composer.comment(composer.notes()[0], {});
composer.putBack("a", "", [], [{ quote: "原文", body: "没发出去" }]);
save({ ...composer.notes().find((n) => n.body === "一"), body: "改" });
assert(bodies() === "没发出去,改,二", "edited in place " + bodies());
composer.comment(composer.notes()[2], {});
composer.putBack("a", "", [], [{ quote: "原文", body: "又一条" }]);
save(null);
assert(bodies() === "又一条,没发出去,改", "removed " + bodies());
assert(composer.hasNotes(), "closing the page asks first");
composer.syncScope();
over = composer;
composer.syncScope();
assert(!closed && composer.scope() === "a", "the same draft stays");
composer.comment({ file: "a.html", start: "2", quote: "x" }, {});
over = {};
scope = "c"; composer.syncScope(); scope = "a"; composer.syncScope();
assert(!closed, "a page over another composer stays");
over = composer;
scope = "b"; composer.syncScope();
save({ file: "a.html", body: "晚了" });
assert(closed === 1 && !bodies(), "another draft closes the page and takes none of its notes");
assert(composer.hasNotes(), "nor are the parked ones lost without asking");
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// A page opened to be used keeps its place: web links get a tab, downloads go on, other links do nothing. Escape goes
// back a step unless the page took it, or has a dialog of its own to close.
func TestHtmlPageBridge(t *testing.T) {
	t.Parallel()
	script := `
const assert = (ok, m) => { if (!ok) throw new Error(m || "failed"); };
` + cutJS(t, "07l-project-review-frame.js", "  function porBridge(", "  // live: the file to use") + `
const run = (live) => {
  const on = {}, told = [];
  let dialog = null, popovers = [], port, changed, later = [];
  const document = { querySelector: () => dialog, querySelectorAll: () => popovers, head: { append() {} }, createElement: () => ({ remove() {} }), documentElement: {} };
  const Ev = class { preventDefault() { this.defaultPrevented = true; } };
  new Function("window", "parent", "addEventListener", "MessageChannel", "Event", "document", "setTimeout", "requestAnimationFrame", "getSelection", "MutationObserver", "(" + porBridge.toString() + ")(true," + live + ")")(
    { navigation: { addEventListener: (_, f) => { on.navigate = [f]; } } }, { postMessage() {} }, (t, f) => { (on[t] ||= []).push(f); },
    class { port1 = port = { postMessage: (m) => told.push(m) }; }, Ev, document, (f) => later.push(f), () => {}, () => null, class { constructor(f) { changed = f; } observe() {} disconnect() {} });
  const fire = (type, props) => { const e = Object.assign(new Ev(), { isTrusted: true, stopImmediatePropagation() {} }, props); on[type].forEach((f) => f(e)); later.splice(0).forEach((f) => f()); return e; };
  const link = (attrs) => { const a = { attrs, getAttribute: (k) => attrs[k], hasAttribute: (k) => k in attrs, setAttribute(k, v) { attrs[k] = v; } }; return [a, fire("click", { target: { closest: () => a } })]; };
  const escapes = (props) => { told.length = 0; fire("keydown", { key: "Escape", ...props }); return told.filter((m) => m.escape).length; };
  return { fire, link, escapes, tool: (tool) => port.onmessage({ data: { tool } }), dialog: (d) => { dialog = d; }, popovers: (list) => { popovers = list; }, onEscape: (list) => { on.keydown[1] = () => changed(list); } };
};
const page = run(true), shot = run(false);
let [a, e] = page.link({ href: " https://a.dev/x" });
assert(!e.defaultPrevented && a.attrs.target === "_blank" && a.attrs.rel.includes("noopener"), "a web link opens beside");
assert(page.link({ href: "other.html" })[1].defaultPrevented && page.link({ href: "javascript:x()" })[1].defaultPrevented, "nothing replaces the page");
assert(!page.link({ href: "#top" })[1].defaultPrevented && !page.link({ href: "blob:x", download: "" })[1].defaultPrevented, "anchors and downloads work");
assert(!page.fire("navigate", { cancelable: true, downloadRequest: "" }).defaultPrevented && page.fire("navigate", { cancelable: true, downloadRequest: null }).defaultPrevented, "a download is no navigation");
assert(shot.link({ href: "https://a.dev" })[1].defaultPrevented && shot.link({ href: "blob:x", download: "" })[1].defaultPrevented && shot.fire("navigate", { cancelable: true, downloadRequest: "" }).defaultPrevented, "a saved snapshot lets none of them out");
assert(page.escapes() === 1 && page.escapes({ defaultPrevented: true }) === 0 && page.escapes({ isTrusted: false }) === 0);
assert(page.escapes({ isComposing: true }) === 0 && page.escapes({ keyCode: 229 }) === 0, "an input method takes its own");
const form = (attrs) => ({ getAttribute: (k) => attrs[k] ?? null });
assert(page.fire("submit", { target: form({}) }).defaultPrevented, "a form nobody handles does not start the page over");
assert(!page.fire("submit", { target: form({ method: "dialog" }) }).defaultPrevented && !page.fire("submit", { target: form({ target: "_blank" }) }).defaultPrevented);
page.popovers([{ popover: "auto" }]);
assert(page.escapes() === 0, "a popover the key closes");
page.popovers([{ popover: "manual" }]);
assert(page.escapes() === 1, "a notice that stays up does not hold the key");
page.dialog({});
assert(page.escapes() === 0, "the page's own dialog closes first");
page.tool("note");
assert(page.escapes() === 1, "annotating ends whatever the page shows");
const popup = run(true);
const was = (oldValue) => [{ type: "attributes", target: { getAttribute: () => "" }, attributeName: "hidden", oldValue }];
popup.onEscape(was(null));
assert(popup.escapes() === 0, "the key closed something of the page's");
popup.onEscape(was(""));
assert(popup.escapes() === 1, "nothing was left to close");
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// The page to use comes back when it leaves or reloads, answering only to its latest showing. One that leaves at once
// every time stops, as a saved snapshot does the first time.
func TestHtmlPageComesBack(t *testing.T) {
	t.Parallel()
	script := `
const assert = (ok, m) => { if (!ok) throw new Error(m || "failed"); };
const tx = (k, s) => s, esc = (s) => s, HTML_SANDBOX_ATTR = "allow-scripts allow-forms";
` + cutJS(t, "07l-project-review-frame.js", "  const porOtherDirective", "  // Ambiguous or missing") +
		cutJS(t, "07l-project-review-frame.js", "  function porBridge(", "  // Keep responsive documents") + `
const open = (live) => {
  const heard = new Set(), host = { history: { length: 1 }, addEventListener: (_, f) => heard.add(f), removeEventListener: (_, f) => heard.delete(f) };
  const frame = { ownerDocument: { defaultView: host }, contentWindow: {}, setAttribute(k, v) { this[k] = v; }, addEventListener(_, f) { this.load = f; }, removeEventListener() {} };
  let ports = 0;
  porFrame(frame, "<h1>Hi</h1>", () => ports++, live);
  const key = () => /,"([^"]*)"\);<\/script>/.exec(frame.srcdoc)?.[1];
  const hello = (k = key()) => {
    const port = { start() {}, close() {}, addEventListener(_, f) { this.say = (data) => f({ data }); } };
    for (const f of [...heard]) f({ source: frame.contentWindow, data: "calico:review" + k, ports: [port] });
    return port;
  };
  return { frame, host, key, hello, ports: () => ports, stopped: () => frame.sandbox === "" };
};
let now = 10000;
Date.now = () => now;
const page = open(true), first = page.key();
let port = page.hello(first);
page.hello(first);
assert(page.ports() === 1, "a showing answers once");
page.frame.load(); now += 5000;
port.say({ navigated: true });
assert(page.key() !== first && !page.stopped() && page.frame.srcdoc.includes("<h1>Hi</h1>"), "shown afresh");
page.hello(first);
assert(page.ports() === 1, "the page on its way out has no say");
port = page.hello();
assert(page.ports() === 2, "the new one gets its port");
page.frame.load(); page.frame.load();
assert(!page.stopped() && page.key(), "a second load is a page of somewhere else");
for (let i = 0; i < 3; i++) page.hello().say({ navigated: true });
assert(page.stopped(), "one that never stays is given up");
const stay = (props, step) => {
  const p = open(true);
  for (let i = 0; i < 4; i++) { const port = p.hello(); p.frame.load(); step(p); port.say({ navigated: true, ...props }); if (p.stopped()) return false; }
  return true;
};
assert(stay({ used: true }, () => {}), "pressing reset over and over is no loop");
assert(stay({}, () => { now += 3000; }), "nor is a page that refreshes itself now and then");
assert(!stay({}, (p) => { now += 3000; p.host.history.length++; }), "one that keeps going elsewhere is, however slowly");
const shot = open(false);
assert(shot.key() === "" && shot.frame.sandbox === "allow-scripts");
shot.hello().say({ navigated: true });
assert(shot.stopped(), "a snapshot stops at once");
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
