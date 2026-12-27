package web

import "testing"

// While a topic is shown the notebook's lists are that topic's, its row stands out with its workers, and leaving brings
// the overview back as it was.
func TestNotebookShowsTheTopicsOwn(t *testing.T) {
	t.Parallel()
	script := `
const assert = require("node:assert/strict");
const { bootNotebook, flushMicrotasks, ago, mkTopic, mkSup } = require("./testdata/notebook-dom.cjs");

const file = (name, topic, root_id, mins, extra) => ({ kind: "file", path: "~/w/" + name, name, title: name, ext: name.split(".").pop(), topic, root_id, at: ago(mins), ...extra });
const link = (title, url, topic, root_id, mins) => ({ kind: "link", url, name: new URL(url).host, title, ext: "doc", topic, root_id, at: ago(mins) });
const notebook = {
  date: "2026-12-24", tasks: [], okr: null,
  plans: [{ id: "p1", title: "别的目标", status: "doing" }, { id: "p2", title: "又一个", status: "doing" }, { id: "p3", title: "分页上线", status: "doing" }],
  artifacts: [
    file("other.md", "发布", "e20", 1), link("设计 <b>", "https://docs.example.com/a?x=1&y=2", "分页", "e10", 5),
    file("stray.md", "发布", "e10", 6), // written in the topic's thread, about another one
    file("bench.csv", "", "e10", 7), file("a.png", "分页", "e10", 8), file("b.md", "分页", "e10", 9),
  ],
  timers: [
    { id: "m1", spec: "daily 09:00", text: "全局巡检", next_run: ago(-60) },
    { id: "m2", spec: "in 2h", text: "看 CI", next_run: ago(-120), topic: "分页", root_id: "e10" },
    { id: "m3", spec: "in 3h", text: "催一下", next_run: ago(-180), target: "wk-own" },
    { id: "m4", spec: "in 3h", text: "只是提到", next_run: ago(-190), target: "wk-said" },
  ],
};
const topics = () => [
  mkTopic("e30", "甲", { unread: true, latest_role: "calico", mins: 1 }), mkTopic("e31", "乙", { unread: true, latest_role: "calico", mins: 2 }), mkTopic("e32", "丙", { unread: true, latest_role: "calico", mins: 3 }),
  mkTopic("e10", "分页", {
    mins: 4, total_count: 2, active_workers: ["wk-own"], workers: ["wk-own", "wk-done", "wk-stop", "wk-old", "wk-said"],
    worker_links: { "wk-own": { owns: true }, "wk-done": { owns: true }, "wk-stop": { owns: true }, "wk-old": { owns: true }, "wk-said": { entry_id: "e10" } },
    progress: { task_id: "t", done: 2, total: 5, current: "补单测" },
  }),
  mkTopic("e20", "发布", { mins: 50 }),
];
const unnamed = { ...mkTopic("e50", "", { mins: 6 }), title: "周末去哪玩", entry_ids: ["e50", "e51", "e501"], total_count: 3 };
const workers = [
  { name: "wk-own", label: "写单测", status: "working", topic: "分页", created_at: ago(12) },
  { name: "wk-done", label: "查日志", status: "done", topic: "分页", ended: true, report_at: ago(30), created_at: ago(90) },
  { name: "wk-stop", label: "跑压测", status: "done", topic: "分页", ended: true, stopped: true, ended_at: ago(65), created_at: ago(90) },
  { name: "wk-old", label: "昨天的", status: "done", topic: "分页", ended: true, report_at: ago(3000), created_at: ago(3100) },
  { name: "wk-said", label: "只是提到", status: "done", topic: "", ended: true, report_at: ago(10), created_at: ago(90) },
];
const todos = [{ id: "e21", topic: "发布", summary: "确认发布", at: ago(5) }, { id: "e11", topic: "分页", summary: "点一次确认", at: ago(6) }];
const text = (el) => el.textContent.replace(/\s+/g, " ").trim();

(async () => {
  let views = 0, fail = true, kept = [file("two-weeks-ago.md", "分页", "e10", 20000)];
  const { dom, T, asked, storeMap } = bootNotebook({
    api: (url) => {
      if (!url.startsWith("/api/super/topics/view")) return null;
      views++;
      if (fail) throw new Error("offline");
      return { topic: topics()[3], entries: [], has_older: false, has_newer: false, artifacts: [file("bench.csv", "分页", "e10", 7), ...kept] };
    },
  });
  const $ = (id) => dom.getEl(id), files = () => $("np-files-list").querySelectorAll(".np-file"), titles = () => [...files()].map((f) => text(f.querySelector(".np-file-title")));
  const timers = () => [...$("np-timers-list").querySelectorAll(".np-timer-txt")].map(text), sec = (k) => $("np-sec-" + k);
  const rows = () => [...dom.thPopList.querySelectorAll(".th-pop-item")].map((r) => r.dataset.thTopic), compact = () => [...dom.thPopList.children].filter((c) => c.classList.contains("th-card")).map((c) => c.querySelector(".th-pop-item").dataset.thTopic);
  const sup = mkSup(topics(), { workers, todos });
  T.init(sup, {}, { notebook });
  T.renderNotebook();

  // The overview: everything, links as links.
  assert.equal($("np-files-title").textContent, "近期产物");
  assert.deepEqual([titles().length, timers().length, $("np-todos-list").querySelectorAll(".np-todo").length], [6, 4, 2]);
  const a = files()[1];
  assert.deepEqual([a.tagName, a.getAttribute("href"), a.getAttribute("target"), a.getAttribute("rel")], ["A", "https://docs.example.com/a?x=1&y=2", "_blank", "noopener noreferrer"]);
  assert.equal(text(a.querySelector(".np-file-title")), "设计 <b>", "a title is text");
  assert.ok(text(a.querySelector(".np-file-sub")).startsWith("分页 · "), "names its topic");
  assert.equal(compact().includes("分页"), false, "the fourth row is folded away on the compact card");

  // The topic: its own, folded at first; its row drawn on the compact card although three come before it.
  T.enterTopic("e10", "e101", "分页");
  assert.deepEqual([$("np-files-title").textContent, $("np-timers-title").textContent], ["本话题产物", "本话题定时"]);
  assert.deepEqual(titles(), ["设计 <b>", "bench.csv", "a.png", "b.md"], "neither another topic's nor one about another topic");
  assert.deepEqual(timers(), ["看 CI", "催一下"], "by topic, or by a worker of its own");
  assert.deepEqual([...$("np-todos-list").querySelectorAll(".np-plan-title")].map(text), ["点一次确认"]);
  assert.equal(text($("np-plans-list").querySelector(".np-plan-title")), "分页上线", "the goal that names the topic comes first");
  assert.deepEqual([sec("files").classList.contains("is-folded"), sec("timers").classList.contains("is-folded"), sec("plans").classList.contains("is-folded")], [true, true, false]);
  assert.deepEqual(compact(), ["甲", "乙", "丙", "分页"]);
  assert.equal(rows().filter((r) => r === "分页").length, 1, "drawn once");
  T.setNotesExpanded(true);
  assert.deepEqual([compact(), rows().filter((r) => r === "分页").length], [["甲", "乙", "丙"], 1], "expanded, the row is in its own place");
  T.setNotesExpanded(false);
  assert.deepEqual(compact(), ["甲", "乙", "丙", "分页"]);
  const card = dom.thPopList.querySelector(".th-card.is-topic-focused");
  assert.equal(card.querySelector(".th-pop-item").getAttribute("aria-pressed"), "true");
  assert.equal(text(card.querySelector(".th-pop-preview")), "补单测");
  assert.deepEqual([...card.querySelectorAll(".th-wk-sub")].map((w) => text(w)), ["写单测12m", "查日志完工 · 30m", "跑压测已中止 · 1h"], "not one only mentioned, nor one from days ago");
  assert.equal(dom.thPopList.querySelectorAll(".th-wk-sub").length, 3, "other rows step back");

  // Its messages were all on the page, so the notebook asks the Hub for older artifacts itself, once per opening.
  const settle = async () => { for (let i = 0; i < 6; i++) await flushMicrotasks(); };
  await settle();
  T.renderNotebook();
  assert.deepEqual([views, titles().length], [1, 4], "a failure leaves what there is, and is not asked over and over");
  fail = false;
  T.exitTopic();
  T.enterTopic("e10", "e101", "分页");
  await settle();
  assert.equal(views, 2);
  assert.deepEqual(titles(), ["设计 <b>", "bench.csv", "a.png", "b.md", "two-weeks-ago.md"], "each once, latest first");
  T.renderNotebook();
  await settle();
  assert.equal(views, 2, "asked once");

  // The same document linked again, to another part of it or copied with a share mark, is one row: its latest.
  T.setNotebook({ ...notebook, artifacts: [link("设计 二", "https://docs.example.com/a/?y=2&x=1&from=from_copylink#part", "分页", "e10", 3), ...notebook.artifacts] });
  assert.deepEqual(titles(), ["设计 二", "bench.csv", "a.png", "b.md", "two-weeks-ago.md"]);
  T.setNotebook(notebook);

  // A message deleted since takes its file along, although nothing else says so: the notebook is due for a refresh, and
  // the topic's list is asked for again.
  kept = [];
  const due = T.refreshSig();
  T.pushSup({ ...mkSup(topics(), { workers, todos }), chat_revision: 1 });
  assert.notEqual(T.refreshSig(), due);
  assert.equal(T.refreshSig(), T.refreshSig());
  await settle();
  assert.deepEqual([views, titles()], [3, ["设计 <b>", "bench.csv", "a.png", "b.md"]]);

  // Opening its files is remembered apart from the overview's.
  T.toggleFold("files");
  assert.deepEqual([sec("files").classList.contains("is-folded"), storeMap.get("calico.notesFold")], [false, '["topic-files"]']);
  assert.deepEqual([$("np-files-more").hidden, $("np-files-more").textContent], [false, "+1"], "three of four");

  // A topic with nothing of its own shows no empty sections, whichever tab is up.
  T.enterTopic("e30", "e301", "甲");
  assert.deepEqual(["files", "timers", "todos"].map((k) => sec(k).hidden), [true, true, true]);
  assert.equal(sec("plans").hidden, false);

  // A thread without a name: the Hub calls its files' topic by its title, and a to-do in it may be any of its messages.
  const said = { id: "e51", role: "calico", text: "点一下", at: ago(6), re: { entry: "e50" } };
  T.pushSup({ ...mkSup([...topics(), unnamed], { workers, todos: [...todos, { id: "e51", summary: "订票", at: ago(6) }] }), entries: [...mkSup([...topics(), unnamed]).entries, said] });
  T.setNotebook({ ...notebook, artifacts: [...notebook.artifacts, file("route.md", "周末去哪玩", "e50", 2)] });
  T.enterTopic("e50", "e501");
  assert.deepEqual([titles(), [...$("np-todos-list").querySelectorAll(".np-plan-title")].map(text)], [["route.md"], ["订票"]]);
  T.setNotebook(notebook);
  T.pushSup(mkSup(topics(), { workers, todos }));

  T.exitTopic();
  T.render();
  assert.deepEqual([$("np-files-title").textContent, titles().length, timers().length, sec("files").hidden, sec("files").classList.contains("is-folded")], ["近期产物", 6, 4, false, false]);
  assert.equal(dom.thPopList.querySelectorAll(".is-topic-focused").length, 0);

  // The bar of tabs gets another width (a drawer, the notebook beside it): the tab shown comes back into sight.
  T.enterTopic("e10", "e101", "分页");
  const seen = [], tab = $("tc-track").querySelector(".tc-seg-item.is-selected");
  tab.scrollIntoView = () => seen.push(tab.dataset.tcTopic);
  dom.fireAllRO();
  assert.deepEqual(seen, ["分页"]);
  console.log("OK", asked.length);
})().catch((err) => { console.error(err); process.exit(1); });
`
	if out, err := runNodeScript(t, ".", script); err != nil {
		t.Fatalf("notebook topic scope: %v\n%s", err, out)
	}
}
