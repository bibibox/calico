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
		cutJS(t, "07n-html-notes.js", "  const hnShown", "  async function openHtmlNotes(") +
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
`
	if out, err := runNodeScript(t, "", script); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
