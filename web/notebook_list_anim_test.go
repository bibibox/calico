package web

import "testing"

// The notebook's list of topics on a real (small) DOM: redrawing keeps each row's elements, rows glide to their new
// places from one read pass, what is hidden stays out of it, and an event in mid-glide neither restarts nor strands it.
func TestNotebookTopicListMorph(t *testing.T) {
	t.Parallel()
	script := `
const assert = require("node:assert/strict");
const { bootNotebook, flushMicrotasks, ago, mkTopic, mkSup } = require("./testdata/notebook-dom.cjs");
const { dom, T, seen } = bootNotebook();

(async () => {
  // ── 1. Initial render (3 active, 1 inactive closed) via real keyed morph (zero innerHTML fallback) ──
  const baseTopics = () => [
    mkTopic("e2", "Topic Two", { unread: true, latest_role: "calico", mins: 4 }),
    mkTopic("e1", "Topic One", { active_workers: ["wk-1"], workers: ["wk-1"], mins: 2 }),
    mkTopic("e3", "Topic Three", { active_workers: ["wk-3"], workers: ["wk-3"], mins: 5 }),
    mkTopic("e9", "Old History", { closed: true, mins: 90 }),
  ];
  const baseWorkers = () => [
    { name: "wk-1", label: "Worker 1", status: "working", topic: "Topic One", created_at: ago(2) },
    { name: "wk-3", label: "Worker 3", status: "working", topic: "Topic Three", created_at: ago(5) },
  ];
  T.init(mkSup(baseTopics(), { workers: baseWorkers() }), {}, { expanded: false, inactiveOpen: false });
  assert.equal(seen.innerHTMLSets, 0, "must NEVER fall back to thPopList.innerHTML");

  // ── 2. P0-2: .np-th-inactive-body inert / aria-hidden sync across state changes ──
  const inactBody = dom.thPopList.querySelector(".np-th-inactive-body");
  assert.ok(inactBody, "inactive body rendered");
  assert.equal(inactBody.inert, true, "closed inactive body starts inert=true");
  assert.equal(inactBody.getAttribute("aria-hidden"), "true", "closed inactive body starts aria-hidden=true");

  T.setInactiveOpen(true);
  T.pushSup(mkSup([
    ...baseTopics().slice(0, 3),
    mkTopic("e9", "Old History Updated", { closed: true, mins: 90 }),
  ], { workers: baseWorkers() }));
  const inactBodyAfter = dom.thPopList.querySelector(".np-th-inactive-body");
  assert.equal(inactBodyAfter, inactBody, ".np-th-inactive-body node preserved across morph");
  assert.equal(inactBodyAfter.inert, false, "P0-2 open inactive body clears inert");
  assert.equal(inactBodyAfter.hasAttribute("inert"), false, "P0-2 open inactive body removes inert attr");
  assert.equal(inactBodyAfter.getAttribute("aria-hidden"), null, "P0-2 open inactive body clears aria-hidden");

  T.setInactiveOpen(false);
  T.pushSup(mkSup([
    ...baseTopics().slice(0, 3),
    mkTopic("e9", "Old History Again", { closed: true, mins: 90 }),
  ], { workers: baseWorkers() }));
  assert.equal(inactBodyAfter.inert, true, "P0-2 re-closed inactive body restores inert=true");
  assert.equal(inactBodyAfter.getAttribute("aria-hidden"), "true", "P0-2 re-closed inactive body restores aria-hidden=true");

  // ── 3. P1-3 Cross-container 3<->4 reuse + dot preservation + visibility filter + R/W separation + P1-2 #np-ref single FLIP ──
  const card3 = dom.thPopList.querySelectorAll(".th-card")[2];
  assert.equal(card3.querySelector("[data-th-pick]")?.getAttribute("data-th-pick"), "e3", "card3 is e3 at index 2");
  const dot3 = card3.querySelector(".th-pop-dot");
  const subDot3 = card3.querySelector(".th-wk-sub .th-pop-dot");
  assert.ok(dot3 && subDot3, "card3 has both title dot and worker sub dot");
  let dotDetaches = 0;
  dot3._onDotDetach = () => { dotDetaches++; };
  subDot3._onDotDetach = () => { dotDetaches++; };

  // Expand notebook so row 3->4 move into .np-fold-more is visible; keep inactive closed to verify visibility skip.
  T.setExpanded(true);
  dom.clearAnims();
  dom.clearMoveBefore();
  const rwTrace = [];
  dom.setRWLog(rwTrace);

  // Add e0 at top (pending) -> pushes e3 from direct child #2 into brand-new .np-fold-more!
  T.pushSup(mkSup([
    mkTopic("e0", "Urgent New Topic", { pending_ids: ["e01"], pending_kind: "opt", focus_id: "e01", mins: 1 }),
    ...baseTopics().slice(0, 3),
    mkTopic("e9", "Old History Again", { closed: true, mins: 90 }),
  ], {
    pending: [{ id: "e01", topic: "Urgent New Topic", kind: "opt", at: ago(1) }],
    workers: baseWorkers(),
  }));
  dom.setRWLog(null);

  // Verify card3 & its dots were reused across thPopList -> .np-fold-more via moveBefore!
  const foldMore = dom.thPopList.querySelector(".np-fold-more:not(.np-th-inactive-fold)");
  assert.ok(foldMore, ".np-fold-more created for 4th active topic");
  const movedCard3 = foldMore.querySelector(".th-card");
  assert.equal(movedCard3, card3, "P1-3 card e3 reused across thPopList -> .np-fold-more");
  assert.equal(movedCard3.querySelector(".th-pop-dot"), dot3, "P1-3 .th-pop-dot preserved across 3->4 move");
  assert.equal(movedCard3.querySelector(".th-wk-sub .th-pop-dot"), subDot3, "P1-3 worker .th-pop-dot preserved across 3->4 move");
  assert.equal(dotDetaches, 0, "live dots were never detached");
  assert.ok(dom.getMoveBefore().some((c) => c.node === card3), "moveBefore used to move card3 atomically");

  // Verify strict Read-Then-Write separation (zero W followed by R after Phase 2 morph)!
  const firstW = rwTrace.findIndex((x) => x.op === "W");
  const lastR = rwTrace.map((x) => x.op).lastIndexOf("R");
  assert.ok(firstW > 0, "recorded reads and writes");
  assert.ok(lastR < firstW, "P1-3 strict read/write separation (zero getBoundingClientRect after el.animate)");

  // Verify P1-2: #np-ref animated ONCE, inner ref sections NOT animated separately!
  const anims1 = [...dom.getAnims()];
  assert.equal(anims1.filter((a) => a.el === dom.npRef).length, 1, "P1-2 #np-ref gets exactly 1 FLIP");
  assert.equal(anims1.filter((a) => a.el === dom.npSecPlans || a.el === dom.npSecFiles || a.el === dom.npSecTimers).length, 0, "P1-2 inner ref sections not separately FLIPped");

  // Verify P1-3 visibility filtering: card inside closed .np-th-inactive-body NOT sampled or animated!
  const closedHistCard = dom.thPopList.querySelector(".np-th-inactive-body .th-card");
  assert.equal(rwTrace.some((x) => x.el === closedHistCard), false, "P1-3 closed inactive card skipped from R/W");

  // Verify P1-2 enter delay 45ms + backwards fill on newly entered e0!
  const card0 = dom.thPopList.querySelectorAll(".th-card")[0];
  const fade0 = T.fadeFor(card0);
  assert.ok(fade0, "P1-1 entered card e0 tracked in fade slot");
  assert.equal(fade0.options.delay, 45, "P1-2 enter fade uses 45ms delay");
  assert.equal(fade0.options.fill, "backwards", "P1-2 enter fade uses backwards fill");
  assert.equal(fade0.keyframes[0].opacity, 0, "P1-1 fade slot animates opacity only");
  assert.equal(fade0.keyframes[0].transform, undefined, "P1-1 fade slot does not mix transform");

  // ── 4. P0-1 Guards while thPopList._nbAnims active + P1-1 Promise.allSettled & pure-text preservation ──
  assert.ok(dom.thPopList._nbAnims && dom.thPopList._nbAnims.length > 0, "_nbAnims active during FLIP");
  assert.equal(T.gmNotes(), null, "P0-1 gmNotes() returns null while _nbAnims active");
  assert.equal(T.readScrollEdge(), null, "P0-1 readNotebookScrollEdge() returns null while _nbAnims active");
  const edgeBeforeRO = seen.scrollEdge;
  dom.fireAllRO();
  assert.equal(seen.scrollEdge, edgeBeforeRO, "P0-1 npScrollRO silenced while _nbAnims active");

  // Pure text refresh (same layoutSig) must PRESERVE in-flight FLIP & fade!
  T.pushSup(mkSup([
    mkTopic("e0", "Urgent New Topic (edited)", { pending_ids: ["e01"], pending_kind: "opt", focus_id: "e01", mins: 1 }),
    ...baseTopics().slice(0, 3),
    mkTopic("e9", "Old History Again", { closed: true, mins: 90 }),
  ], {
    pending: [{ id: "e01", topic: "Urgent New Topic (edited)", kind: "opt", at: ago(1) }],
    workers: baseWorkers(),
  }));
  assert.equal(anims1.some((a) => a.cancelled), false, "P0-1 pure text update preserves in-flight FLIP");
  assert.equal(fade0.cancelled, false, "P0-1 pure text update preserves in-flight fade");

  // P1-1 Promise.allSettled: finishing shorter slide (195ms) must NOT clear _nbAnims while 240ms FLIP is pending!
  const flipBatch1 = dom.thPopList._nbAnims;
  const shorter = flipBatch1.find((a) => a.options?.duration < 240);
  const longer = flipBatch1.filter((a) => a !== shorter);
  assert.ok(shorter && longer.length > 0, "batch has both shorter enter slide and longer FLIP");
  shorter.finish();
  await flushMicrotasks();
  assert.equal(dom.thPopList._nbAnims, flipBatch1, "P1-1 shorter animation finish must NOT prematurely clear _nbAnims");

  // High-frequency SSE interruption: SSE #2 arrives mid-flight while e0 fade0 is STILL running!
  dom.clearAnims();
  T.pushSup(mkSup([
    mkTopic("e00", "Second Burst Topic", { pending_ids: ["e001"], pending_kind: "opt", focus_id: "e001", mins: 0 }),
    mkTopic("e0", "Urgent New Topic (edited)", { pending_ids: ["e01"], pending_kind: "opt", focus_id: "e01", mins: 1 }),
    ...baseTopics().slice(0, 3),
    mkTopic("e9", "Old History Again", { closed: true, mins: 90 }),
  ], {
    pending: [
      { id: "e001", topic: "Second Burst Topic", kind: "opt", at: ago(0) },
      { id: "e01", topic: "Urgent New Topic (edited)", kind: "opt", at: ago(1) },
    ],
    workers: baseWorkers(),
  }));
  assert.equal(fade0.cancelled, false, "P1-1 high-frequency SSE interrupt keeps unfinished opacity fade alive");
  assert.equal(longer.every((a) => a.cancelled), true, "P1-1 previous FLIP animations cancelled on interrupt");
  assert.ok(dom.getAnims().some((a) => a.el === card0 && a.keyframes[0].transform), "P1-1 interrupted card0 gets new transform FLIP");

  // Finish all anims in batch 2 -> _nbAnims clears cleanly and schedules scroll edge!
  const flipBatch2 = [...dom.thPopList._nbAnims];
  const edgeBeforeDone = seen.scrollEdge;
  for (const a of flipBatch2) a.finish();
  await flushMicrotasks();
  assert.equal(dom.thPopList._nbAnims, null, "P1-1 allSettled clears _nbAnims when every anim finishes");
  assert.ok(seen.scrollEdge > edgeBeforeDone, "P1-1 scroll edge rescheduled after settle");

  // P0-1: stopNotebookTransition() cancels both _nbAnims and _nbFadeAnims!
  // Trigger a new animation batch first
  T.pushSup(mkSup([
    mkTopic("e0", "Urgent New Topic (edited)", { pending_ids: ["e01"], pending_kind: "opt", focus_id: "e01", mins: 1 }),
    ...baseTopics().slice(0, 3),
    mkTopic("e9", "Old History Again", { closed: true, mins: 90 }),
  ], {
    pending: [{ id: "e01", topic: "Urgent New Topic (edited)", kind: "opt", at: ago(1) }],
    workers: baseWorkers(),
  }));
  assert.ok(dom.thPopList._nbAnims?.length > 0, "FLIP active before stopNotebookTransition");
  const activeBeforeStop = [...dom.thPopList._nbAnims];
  T.stopTrans();
  assert.equal(dom.thPopList._nbAnims, null, "P0-1 stopNotebookTransition clears _nbAnims");
  assert.equal(activeBeforeStop.every((a) => a.cancelled), true, "P0-1 stopNotebookTransition cancels all FLIP anims");
  assert.equal(T.fadeSize(), 0, "P0-1 stopNotebookTransition cancels and clears fade anims");

  // P0-1: emptying list cancels prevAnims even though canAnim=false!
  // Move e3 back from 4th to 3rd (cross-container 4->3 reuse!)
  T.pushSup(mkSup([
    ...baseTopics().slice(0, 3),
    mkTopic("e9", "Old History Again", { closed: true, mins: 90 }),
  ], { workers: baseWorkers() }));
  assert.equal(dom.thPopList.querySelectorAll(".th-card")[2], card3, "P1-3 card3 reused back 4->3 into thPopList");
  const animsBeforeEmpty = [...(dom.thPopList._nbAnims || [])];
  assert.ok(animsBeforeEmpty.length > 0, "FLIP active before empty list");
  T.pushSup(mkSup([], { earlier: true }));
  assert.equal(dom.thPopList._nbAnims, null, "P0-1 emptying list clears _nbAnims despite canAnim=false");
  assert.equal(animsBeforeEmpty.every((a) => a.cancelled), true, "P0-1 emptying list cancels prevAnims");

  // ── 5. P1-4 & P2-2 Key Uniqueness + main-view active/inactive FLIP & zero double-FLIP ──
  const soloFold = dom.thPopList.querySelector(".np-fold-more");
  assert.ok(soloFold, "soloSearchHtml rendered when list empty & sup.earlier=true");
  assert.equal(T.nbKey(soloFold), "fold-search", "P1-4 soloSearchHtml gets distinct key fold-search");

  // Main-view active + inactive (expanded + open): calm sep, fold-more, fold-inact, .np-th-sec-inactive FLIP + zero double-FLIP + cross active<->inactive reuse
  T.setInactiveOpen(true);
  T.pushSup(mkSup([
    mkTopic("e1", "Focused Active", { active_workers: ["wk-1", "wk-2"], workers: ["wk-1", "wk-2"], mins: 2 }),
    mkTopic("e2", "Urgent Row", { unread: true, latest_role: "calico", mins: 3 }),
    mkTopic("e3", "Calm Row", { mins: 4 }),
    mkTopic("e4", "Extra Calm", { mins: 5 }),
    mkTopic("e9", "Hist One", { closed: true, mins: 80 }),
    mkTopic("e10", "Hist Two", { closed: true, mins: 90 }),
  ], {
    workers: [
      { name: "wk-1", label: "W1", status: "working", topic: "Focused Active", created_at: ago(2) },
      { name: "wk-2", label: "W2", status: "working", topic: "Focused Active", created_at: ago(1) },
    ],
  }));
  const mainSeps = dom.thPopList.querySelectorAll(".np-th-calm-sep");
  assert.equal(mainSeps.length, 1, "main view renders calm separator");
  assert.equal(T.nbKey(mainSeps[0]), "sep", "P2-2 unique key");
  const extraFold = dom.thPopList.querySelector(".np-fold-more:not(.np-th-inactive-fold)");
  const inactFold = dom.thPopList.querySelector(".np-th-inactive-fold");
  assert.equal(T.nbKey(extraFold), "fold-more", "P1-4 extraActive fold key is fold-more");
  assert.equal(T.nbKey(inactFold), "fold-inact", "P1-4 inactive fold key is fold-inact");
  const secInact = dom.thPopList.querySelector(".np-th-sec-inactive");
  const histCard1 = secInact.querySelectorAll(".th-card")[0];
  const histCard2 = secInact.querySelectorAll(".th-card")[1];
  const origHistCard = histCard1;
  const origHistDot = origHistCard.querySelector(".th-pop-dot");
  dom.clearAnims();
  // Add a new active topic -> shifts .np-th-sec-inactive down without double-FLIP on its children
  T.pushSup(mkSup([
    mkTopic("e1", "Focused Active", { active_workers: ["wk-1", "wk-2"], workers: ["wk-1", "wk-2"], mins: 2 }),
    mkTopic("e2", "Urgent Row", { unread: true, latest_role: "calico", mins: 3 }),
    mkTopic("e2b", "Second Urgent", { unread: true, latest_role: "calico", mins: 2 }),
    mkTopic("e3", "Calm Row", { mins: 4 }),
    mkTopic("e4", "Extra Calm", { mins: 5 }),
    mkTopic("e9", "Hist One", { closed: true, mins: 80 }),
    mkTopic("e10", "Hist Two", { closed: true, mins: 90 }),
  ], {
    workers: [
      { name: "wk-1", label: "W1", status: "working", topic: "Focused Active", created_at: ago(2) },
      { name: "wk-2", label: "W2", status: "working", topic: "Focused Active", created_at: ago(1) },
    ],
  }));
  const inactAnims = [...dom.getAnims()];
  assert.ok(inactAnims.some((a) => a.el === secInact && a.keyframes[0].transform), "open .np-th-sec-inactive receives FLIP");
  assert.equal(inactAnims.some((a) => a.el === histCard1 || a.el === histCard2), false, "P1-3 child .th-card inside open .np-th-sec-inactive gets ZERO double FLIP");

  // ── 7. P1-3 Cross active <-> inactive card pool reuse ──
  T.stopTrans();
  T.pushSup(mkSup([
    mkTopic("e1", "Focused Active", { active_workers: ["wk-1", "wk-2"], workers: ["wk-1", "wk-2"], mins: 2 }),
    mkTopic("e9", "Hist One Revived", { unread: true, latest_role: "calico", mins: 0 }),
    mkTopic("e2", "Urgent Row", { unread: true, latest_role: "calico", mins: 3 }),
    mkTopic("e3", "Calm Row", { mins: 4 }),
    mkTopic("e4", "Extra Calm", { mins: 5 }),
    mkTopic("e10", "Hist Two", { closed: true, mins: 90 }),
  ], {
    workers: [
      { name: "wk-1", label: "W1", status: "working", topic: "Focused Active", created_at: ago(2) },
      { name: "wk-2", label: "W2", status: "working", topic: "Focused Active", created_at: ago(1) },
    ],
  }));
  const revivedCard = [...dom.thPopList.children].find((c) => c.classList.contains("th-card") && c.querySelector("[data-th-pick]")?.getAttribute("data-th-pick") === "e9");
  assert.equal(revivedCard, origHistCard, "P1-3 inactive card e9 reused into active list");
  assert.equal(revivedCard.querySelector(".th-pop-dot"), origHistDot, "P1-3 .th-pop-dot preserved across inactive -> active move");

  // ── 6. P1-2 Topic-mode in-place focus (no split) + Focused .th-wk-list > li FLIP & .th-wk-dot preservation ──
  T.stopTrans();
  T.enterTopic("e1", "e11");
  assert.ok(dom.thPopList.querySelectorAll(".th-card").length >= 4, "topic mode keeps all topics in place in thPopList without splitting");
  assert.equal(dom.thPopList.querySelectorAll(".th-card.is-topic-focused").length, 1, "topic mode highlights focused card in place");
  const wkList = dom.thPopList.querySelector(".th-wk-list");
  const wkLi1 = wkList.children[0], wkLi2 = wkList.children[1];
  const wkDot1 = wkLi1.querySelector(".th-wk-dot");
  let wkDotDetaches = 0;
  wkDot1._onDotDetach = () => { wkDotDetaches++; };
  dom.clearAnims();

  // Add a blocked worker wk-0 -> sorts to index 0, shifting wkLi1 & wkLi2 down!
  T.pushSup(mkSup([
    mkTopic("e1", "Focused Active", { active_workers: ["wk-1", "wk-2", "wk-0"], workers: ["wk-1", "wk-2", "wk-0"], mins: 2 }),
    mkTopic("e9", "Hist One Revived", { unread: true, latest_role: "calico", mins: 0 }),
    mkTopic("e2", "Urgent Row", { unread: true, latest_role: "calico", mins: 3 }),
    mkTopic("e3", "Calm Row", { mins: 4 }),
    mkTopic("e4", "Extra Calm", { mins: 5 }),
    mkTopic("e10", "Hist Two", { closed: true, mins: 90 }),
  ], {
    workers: [
      { name: "wk-0", label: "W0 Blocked", status: "blocked", topic: "Focused Active", created_at: ago(1) },
      { name: "wk-1", label: "W1", status: "working", topic: "Focused Active", created_at: ago(2) },
      { name: "wk-2", label: "W2", status: "working", topic: "Focused Active", created_at: ago(1) },
    ],
  }));
  const wkAnims = [...dom.getAnims()];
  assert.equal(wkDotDetaches, 0, "focused .th-wk-dot preserved without detaching");
  assert.ok(wkAnims.some((a) => a.el === wkLi1 && a.keyframes[0].transform), "P1-2 focused .th-wk-list > li sibling receives FLIP");
  assert.ok(wkAnims.some((a) => a.el === wkLi2 && a.keyframes[0].transform), "P1-2 second focused worker li receives FLIP");

  // ── 8. P2-1 layoutSig precision: collapsed 7->8 normal workers must NOT false-trigger FLIP; toggle li FLIPs on worker change ──
  T.stopTrans();
  const mkWks = (n) => Array.from({ length: n }, (_, i) => ({
    name: "wk-f-" + (i + 1), label: "Worker " + (i + 1), status: "working", topic: "Focused Active", created_at: ago(i + 1),
  }));
  const wks7 = mkWks(7);
  T.pushSup(mkSup([
    mkTopic("e1", "Focused Active", { active_workers: wks7.map((w) => w.name), workers: wks7.map((w) => w.name), mins: 2 }),
    mkTopic("e2", "Urgent Row", { unread: true, latest_role: "calico", mins: 3 }),
  ], { workers: wks7 }));
  T.stopTrans();
  dom.clearAnims();
  const wks8 = mkWks(8);
  T.pushSup(mkSup([
    mkTopic("e1", "Focused Active", { active_workers: wks8.map((w) => w.name), workers: wks8.map((w) => w.name), mins: 2 }),
    mkTopic("e2", "Urgent Row", { unread: true, latest_role: "calico", mins: 3 }),
  ], { workers: wks8 }));
  assert.equal(dom.getAnims().length, 0, "P2-1 collapsed 7->8 focused workers does NOT false-trigger FLIP");

  // Expand worker list (all 8 + toggle li), then drop 1 worker -> .th-wk-toggle li shifts up and gets FLIP!
  const toggleBtn = dom.thPopList.querySelector("[data-th-wk-more]");
  assert.ok(toggleBtn, ".th-wk-toggle button rendered for 8 workers");
  dom.thPopList.dispatchEvent({ type: "click", target: toggleBtn });
  T.stopTrans();
  const toggleLi = dom.thPopList.querySelector("[data-th-wk-more]")?.parentElement;
  assert.ok(toggleLi && toggleLi.tagName === "LI", "expanded .th-wk-toggle li present");
  dom.clearAnims();
  T.pushSup(mkSup([
    mkTopic("e1", "Focused Active", { active_workers: wks7.map((w) => w.name), workers: wks7.map((w) => w.name), mins: 2 }),
    mkTopic("e2", "Urgent Row", { unread: true, latest_role: "calico", mins: 3 }),
  ], { workers: wks7 }));
  assert.ok(dom.getAnims().some((a) => a.el === toggleLi && a.keyframes[0].transform), "P1-2 .th-wk-toggle li receives FLIP when worker count shrinks");

  // P0-1: concurrent runNotebookTransition cancels in-flight _nbAnims BEFORE mutateFn runs!
  assert.ok(dom.thPopList._nbAnims?.length > 0, "list FLIP active before runNotebookTransition");
  const inflightBeforeTrans = [...dom.thPopList._nbAnims];
  let animsInsideMutate = "unset";
  T.runTrans(() => { animsInsideMutate = dom.thPopList._nbAnims; }, { isCollapse: true });
  assert.equal(animsInsideMutate, null, "P0-1 runNotebookTransition cancels _nbAnims before mutateFn measures height");
  assert.equal(inflightBeforeTrans.every((a) => a.cancelled), true, "P0-1 runNotebookTransition cancelled all in-flight list FLIPs");
  T.stopTrans();

  // P0-1: hiding pane cancels active _nbAnims even when canAnim=false!
  T.pushSup(mkSup([
    mkTopic("e1", "Focused Active", { active_workers: wks8.map((w) => w.name), workers: wks8.map((w) => w.name), mins: 2 }),
    mkTopic("e2", "Urgent Row", { unread: true, latest_role: "calico", mins: 3 }),
  ], { workers: wks8 }));
  const animsBeforeHide = [...(dom.thPopList._nbAnims || [])];
  assert.ok(animsBeforeHide.length > 0, "list FLIP active before hiding pane");
  T.setNotesOpen(false);
  T.pushSup(mkSup([
    mkTopic("e1", "Focused Active Hidden", { active_workers: wks8.map((w) => w.name), workers: wks8.map((w) => w.name), mins: 2 }),
    mkTopic("e2", "Urgent Row", { unread: true, latest_role: "calico", mins: 3 }),
  ], { workers: wks8 }));
  assert.equal(dom.thPopList._nbAnims, null, "P0-1 hidden pane clears _nbAnims despite canAnim=false");
  assert.equal(animsBeforeHide.every((a) => a.cancelled), true, "P0-1 hidden pane cancels prevAnims");
  T.setNotesOpen(true);

  // ── 9. P2-3 unified title-adjacent pin & trailing rename DOM order ──
  T.exitTopic();
  T.stopTrans();
  T.setDemo(true);
  T.invalidate();
  T.pushSup(mkSup([mkTopic("e1", "Rename Order Test", { unread: true, mins: 1 })]));
  const wrapBefore = dom.thPopList.querySelector(".th-row-wrap");
  assert.ok(wrapBefore.querySelector(".th-title-box .th-pin-btn") && !wrapBefore.querySelector(".th-rename-btn"), "demo mode renders single title-adjacent pin without rename");
  assert.ok(!wrapBefore.querySelector(".th-pin-mark"), "removes legacy static .th-pin-mark");
  T.setDemo(false);
  T.invalidate();
  T.pushSup(mkSup([mkTopic("e1", "Rename Order Test", { unread: true, mins: 1 })]));
  const titleKids = [...wrapBefore.querySelector(".th-title-box").children].map((c) => c.className.split(" ")[0]);
  assert.deepEqual(titleKids, ["th-pop-item", "th-pin-btn"], ".th-title-box keeps single interactive .th-pin-btn directly beside .th-pop-item");
  assert.ok(wrapBefore.querySelector(".th-end .th-rename-btn"), ".th-rename-btn lives cleanly inside trailing .th-end");

  assert.equal(seen.innerHTMLSets, 0, "entire suite completed with ZERO innerHTML fallbacks");
  console.log("OK");
})().catch((err) => { console.error(err); process.exit(1); });
`
	if out, err := runNodeScript(t, ".", script); err != nil {
		t.Fatalf("notebook topic list: %v\n%s", err, out)
	}
}
