package calico

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

func chatDeleteHTTP(t *testing.T, s *Server, h http.Handler, req chatDeleteRequest, want int) chatDeleteResult {
	t.Helper()
	raw, _ := json.Marshal(req)
	r := httptest.NewRequest("POST", "/api/chat/delete", bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	if s != nil {
		r.AddCookie(&http.Cookie{Name: cookieName, Value: s.token})
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("delete %+v: got %d, want %d: %s", req, w.Code, want, w.Body.String())
	}
	var result chatDeleteResult
	if want == 200 {
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
	}
	return result
}

func TestChatDeleteMessageHistory(t *testing.T) {
	s, sp, h := newMemoryTestServer(t)
	sp.mu.Lock()
	keep := sp.addSilentEntryLocked("user", mainThread, "keep", "", "")
	keep.Files = []string{"/tmp/shared.txt"}
	a := sp.addSilentEntryLocked("calico", mainThread, "uniquedeletedtext", "", "")
	a.Files = []string{"/tmp/shared.txt", "/tmp/uniquedeletedtext.txt"}
	b := sp.addSilentEntryLocked("user", mainThread, "follow-up", "", "")
	b.Re = &Quote{Entry: a.ID, Text: a.Text}
	sp.st.Pinned = []string{a.ID, keep.ID}
	sp.st.PendingIDs = []string{a.ID}
	sp.mu.Unlock()
	sp.flush()
	sp.mu.Lock()
	sp.st.Entries = nil // exercise deletion and quote redaction outside the live window
	sp.mu.Unlock()
	if hits := sp.Search(mainThread, a.Text, 10).Results; len(hits) == 0 {
		t.Fatal("missing search fixture")
	}
	req := chatDeleteRequest{ID: a.ID, Scope: "message"}
	chatDeleteHTTP(t, nil, h, req, 401)
	result := chatDeleteHTTP(t, s, h, req, 200)
	if result.Revision != 1 || !slices.Equal(result.IDs, []string{a.ID}) {
		t.Fatal(result)
	}
	sp.flush()
	st, err := loadState(sp.db, s.home)
	if err != nil {
		t.Fatal(err)
	}
	if st.ChatRevision != 1 || len(st.Entries) != 2 || st.Entries[1].ID != b.ID || st.Entries[1].Re != nil || !slices.Equal(st.Pinned, []string{keep.ID}) || len(st.PendingIDs) != 0 {
		t.Fatalf("unexpected surviving state: %+v, pins %v, pending %v, revision %d", st.Entries, st.Pinned, st.PendingIDs, st.ChatRevision)
	}
	if hits := sp.Search(mainThread, a.Text, 10).Results; len(hits) != 0 {
		t.Fatalf("deleted text still searchable: %+v", hits)
	}
	var count int
	if err := sp.db.QueryRow(`SELECT count(*) FROM search_docs WHERE doc_id=? OR body LIKE '%uniquedeletedtext%' OR json_extract(route_json,'$.entry')=?`, "entry:"+a.ID, a.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("stale index: %d %v", count, err)
	}
	var shared string
	if err := sp.db.QueryRow(`SELECT json_extract(route_json,'$.entry') FROM search_docs WHERE doc_id='file:/tmp/shared.txt'`).Scan(&shared); err != nil || shared != keep.ID {
		t.Fatalf("shared file lost: %q %v", shared, err)
	}
	chatDeleteHTTP(t, s, h, req, 404)
}

func TestChatDeleteTurn(t *testing.T) {
	s, sp, h := newMemoryTestServer(t)
	sp.mu.Lock()
	a := sp.addSilentEntryLocked("user", mainThread, "first", "", "")
	b := sp.addSilentEntryLocked("user", mainThread, "parallel", "", "")
	a.Topic = "shared"
	b.Topic = a.Topic
	sp.st.Workers["w1"] = &Worker{Name: "w1", OriginEntry: a.ID, Thread: mainThread}
	event := sp.addSilentEntryLocked("event", mainThread, "spawn", "w1", "spawn")
	reply := sp.addSilentEntryLocked("calico", mainThread, "first answer", "", "")
	reply.Re = &Quote{Entry: a.ID, Text: a.Text}
	other := sp.addSilentEntryLocked("user", mainThread, "new question", "", "")
	other.Re = &Quote{Entry: reply.ID, Text: reply.Text}
	peer := sp.addSilentEntryLocked("user", "peer:other", "private", "", "")
	sp.mu.Unlock()
	sp.flush()
	for _, id := range []string{peer.ID, event.ID} {
		chatDeleteHTTP(t, s, h, chatDeleteRequest{ID: id, Scope: "message"}, 404)
	}
	chatDeleteHTTP(t, s, h, chatDeleteRequest{ID: a.ID, Scope: "all"}, 400)
	preview := chatDeleteRequest{ID: reply.ID, Scope: "preview"}
	p := chatDeleteHTTP(t, s, h, preview, 200)
	if !slices.Equal(p.IDs, []string{a.ID, event.ID, reply.ID}) || len(p.Items) != 3 || p.Items[0].Text != a.Text {
		t.Fatalf("preview %+v", p)
	}
	sp.mu.Lock()
	late := sp.addSilentEntryLocked("calico", mainThread, "late answer", "", "")
	late.TurnOrigin = a.ID
	sp.mu.Unlock()
	req := chatDeleteRequest{ID: reply.ID, Scope: "turn", IDs: p.IDs}
	chatDeleteHTTP(t, s, h, req, 409)
	req.IDs = chatDeleteHTTP(t, s, h, preview, 200).IDs
	if !slices.Equal(req.IDs, []string{a.ID, event.ID, reply.ID, late.ID}) {
		t.Fatal(req.IDs)
	}
	chatDeleteHTTP(t, s, h, req, 200)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	for _, id := range req.IDs {
		if sp.findEntryLocked(id) != nil {
			t.Errorf("retained %s", id)
		}
	}
	if sp.findEntryLocked(b.ID) == nil || sp.findEntryLocked(peer.ID) == nil || sp.findEntryLocked(other.ID) == nil || sp.findEntryLocked(other.ID).Re != nil || sp.st.Workers["w1"] == nil {
		t.Error("unrelated message, worker or quote corrupted")
	}
}

func TestChatDeleteRollback(t *testing.T) {
	s, sp, h := newMemoryTestServer(t)
	sp.mu.Lock()
	e := sp.addSilentEntryLocked("user", mainThread, "keep on error", "", "")
	sp.st.Pinned = []string{e.ID}
	queued := sp.ingestLocked("chat", mainThread, "you", e.Text, "", "", e.ID)
	sp.mu.Unlock()
	sp.flush()
	if _, err := sp.db.Exec(`CREATE TRIGGER fail_delete BEFORE DELETE ON entries BEGIN SELECT RAISE(ABORT, 'test'); END`); err != nil {
		t.Fatal(err)
	}
	chatDeleteHTTP(t, s, h, chatDeleteRequest{ID: e.ID, Scope: "message"}, 500)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if queued.Status != "queued" || sp.st.ChatRevision != 0 || len(sp.st.Entries) != 1 || !slices.Contains(sp.st.Pinned, e.ID) {
		t.Fatal("published a failed deletion")
	}
}

func TestChatDeleteLateReply(t *testing.T) {
	s, sp, h := newMemoryTestServer(t)
	sp.mu.Lock()
	a := sp.addSilentEntryLocked("user", mainThread, "private prompt", "", "")
	tr := &Trigger{ID: sp.st.nextID("t"), Source: "chat", Thread: mainThread, Ref: a.ID, Text: a.Text, Status: "delivered"}
	sp.st.Triggers = append(sp.st.Triggers, tr)
	sp.routerTurnTriggers = []string{tr.ID}
	sp.mu.Unlock()
	reply, _ := sp.ReplyWithTopic(mainThread, "unquoted answer", "", nil, false, nil, SourceMeta{}, false, "")
	if reply.TurnOrigin != a.ID || reply.Re != nil {
		t.Fatalf("unexpected reply origin %q quote %v", reply.TurnOrigin, reply.Re)
	}
	chatDeleteHTTP(t, s, h, chatDeleteRequest{ID: a.ID, Scope: "message"}, 200)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if q := sp.quoteLocked(tr.ID); q != nil {
		t.Errorf("late task reconstructed deleted prompt: %+v", q)
	}
	if got := sp.findEntryLocked(reply.ID); got == nil || got.TurnOrigin != "" {
		t.Error("surviving reply still points to deleted prompt")
	}
}

func TestChatDeleteCachedPagesJS(t *testing.T) {
	requireNode(t)
	const script = `
const assert = require("node:assert/strict");
const vm = require("node:vm");
const src = require("./scripts/web-bundle.cjs").readWebAppJS(process.cwd());
const start = src.indexOf("function reconcileChatDeletion(");
const end = src.indexOf("async function confirmChatDelete(", start);
assert.ok(start > 0 && end > start);
const victim = {id:"e1",role:"user"};
const reply = {id:"e2",role:"calico",re:{entry:"e1",text:"old quote"}};
const page = [victim,reply];
const c = {
 sup:{chat_revision:1}, older:page, tdEntries:page, pendingOlderCommit:{batch:page},
 anchorWin:{entries:page,inPlaceEntries:page}, stickyRenderedQuotes:new Map([["e1",reply]]),
 replyTo:{entry:"e1"}, activeThreadRoot:"e1", searchHits:page, searchFlat:page, searchQuery:"old",
 setReply:r=>c.replyTo=r, closeThreadDrawer:()=>c.activeThreadRoot="", closeSuperSearchFn:null,
 invalidateEntryCaches:()=>{}, hideSearchPanel:()=>{}, $:()=>null, exitAnchorWindowToTail:()=>c.reset=true,
 tx:(_,fallback)=>fallback, esc:s=>s
};
vm.runInNewContext(src.slice(start,end),c);
assert.match(c.deleteChatBtn(victim),/data-delete-chat="e1"/);
assert.equal(c.deleteChatBtn({...victim,thread:"peer:another"}),"");
assert.equal(c.deleteChatBtn({id:"local-123"}),"");
c.reconcileChatDeletion({chat_revision:2,deleted_entries:["e1"]});
for(const entries of [c.older,c.tdEntries,c.anchorWin.entries,c.anchorWin.inPlaceEntries]) {
 assert.equal(entries.length,1);
 assert.equal(entries[0].id,"e2");
 assert.equal(entries[0].re,null);
}
assert.equal(c.replyTo,null);
assert.equal(c.activeThreadRoot,"");
assert.equal(c.pendingOlderCommit,null);
assert.equal(c.stickyRenderedQuotes.size,0);
assert.equal(c.searchFlat.length,0);
assert.equal(c.searchHits.length,0);
assert.ok(!c.reset);
c.replyTo = {entry:"e2", mode:"quote"};
c.reconcileChatDeletion({chat_revision:4,deleted_entries:["e4"],entries:[reply]});
assert.ok(c.reset);
assert.equal(c.replyTo?.entry, "e2", "non-contiguous deletion preserves replyTo when quoted entry survives in snapshot");
c.reconcileChatDeletion({chat_revision:6,deleted_entries:["e5"],entries:[{id:"e3",role:"calico"}]});
assert.equal(c.replyTo, null, "non-contiguous deletion clears replyTo when quoted entry is absent from snapshot");
assert.equal(c.chatDeleteError({status:404}),"消息不存在或不属于主对话");
assert.equal(c.chatDeleteError({status:409}),"本轮消息已变化，请重新确认");
assert.equal(c.chatDeleteError({status:500}),"删除失败，请重试");
assert.equal(c.chatDeleteError({status:503,message:"offline"}),"offline");
const norm = src.indexOf("function normSup(");
const normEnd = src.indexOf("let _agentByNameCache",norm);
assert.ok(norm>0 && normEnd>norm);
let resets=0;
Object.assign(c,{sup:{entries:[]},liveSuperSynced:false,hydratedFromCache:false,anchorWin:null,
 reconcileChatDeletion:()=>resets++, pinnedLocal:new Map(), syncReadCursorFromServer:()=>{}, settleTopicReads:()=>{},
 reconcileClapLocal:()=>{},reconcileDownvoteLocal:()=>{}});
vm.runInNewContext(src.slice(norm,normEnd),c);
assert.equal(c.normSup({chat_revision:9}).chat_revision,9);
assert.equal(resets,0); // first live load in a new tab
c.sup=c.normSup({chat_revision:9,entries:[victim]},{hydrating:true});
c.hydratedFromCache=true;
c.sup=c.normSup({entries:[reply]});
assert.equal(c.sup.entries[0].id,"e2"); // same token, restored DB with no revision
assert.equal(resets,1);
c.liveSuperSynced=true; c.hydratedFromCache=false;
c.sup=c.normSup({chat_revision:3});
assert.equal(resets,2);
assert.equal(c.normSup({chat_revision:2}),c.sup); // late response after live sync
assert.equal(resets,2);
`
	if out, err := runNodeTest(t, "../..", script); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func TestChatDeletePreviewNoWriterLocks(t *testing.T) {
	_, sp, _ := newMemoryTestServer(t)
	sp.mu.Lock()
	e := sp.addSilentEntryLocked("user", mainThread, "**review** [report](https://example.org/path)\n\n[The human picked private metadata]", "", "")
	sp.mu.Unlock()
	sp.flush()
	sp.flushMu.Lock()
	defer sp.flushMu.Unlock()
	sp.searchSyncMu.Lock()
	defer sp.searchSyncMu.Unlock()
	done := make(chan chatDeleteResult, 1)
	go func() {
		r, _ := sp.deleteChat(t.Context(), chatDeleteRequest{ID: e.ID, Scope: "preview"})
		done <- r
	}()
	select {
	case r := <-done:
		if len(r.Items) != 1 || r.Items[0].Text != "review report" {
			t.Fatalf("unexpected preview: %+v", r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("preview blocked on writer locks")
	}
}

func TestChatDeleteQueuedAndSnapshotExpiry(t *testing.T) {
	s, sp, h := newMemoryTestServer(t)
	now := time.Now()
	sp.nowFn = func() time.Time { return now }
	sp.mu.Lock()
	e := sp.addSilentEntryLocked("user", mainThread, "unsent", "", "")
	other := sp.addSilentEntryLocked("user", mainThread, "unrelated", "", "")
	queued := sp.ingestLocked("chat", mainThread, "you", e.Text, "", "", e.ID)
	inFlight := sp.ingestLocked("chat", mainThread, "you", "reserved", "", "", e.ID)
	done := sp.ingestLocked("chat", mainThread, "you", "sent", "", "", e.ID)
	done.Status = "delivered"
	unrelated := sp.ingestLocked("chat", mainThread, "you", other.Text, "", "", other.ID)
	sp.routerDelivering = map[string]bool{inFlight.ID: true}
	sp.mu.Unlock()
	chatDeleteHTTP(t, s, h, chatDeleteRequest{ID: e.ID, Scope: "message"}, 200)
	if queued.Status != "ignored" || inFlight.Status != "queued" || done.Status != "delivered" || unrelated.Status != "queued" {
		t.Fatalf("trigger states: %s %s %s %s", queued.Status, inFlight.Status, done.Status, unrelated.Status)
	}
	st, err := loadState(sp.db, s.home)
	if err != nil {
		t.Fatal(err)
	}
	if tr := st.trigger(queued.ID); tr == nil || tr.Status != "ignored" {
		t.Fatalf("queue state not persisted: %+v", tr)
	}
	if v := s.superStateWithLive(nil); v.ChatRevision != 1 || !slices.Equal(v.DeletedEntries, []string{e.ID}) {
		t.Fatal("missing initial deletion delta")
	}
	now = now.Add(time.Minute)
	if v := s.superStateWithLive(nil); v.ChatRevision != 1 || v.DeletedEntries != nil || sp.lastChatDelete != nil {
		t.Fatal("expired IDs in snapshot or revision lost")
	}
}

func TestChatDeleteTopicAndFileHashes(t *testing.T) {
	s, sp, h := newMemoryTestServer(t)
	sp.mu.Lock()
	older := sp.addSilentEntryLocked("user", mainThread, "original", "", "")
	older.Topic = "Release Notes"
	older.Files = []string{"/tmp/retained.md"}
	latest := sp.addSilentEntryLocked("calico", mainThread, "new version", "", "")
	latest.At = older.At.Add(time.Second)
	latest.Topic = "RELEASE NOTES"
	latest.Files = []string{"/tmp/retained.md", "/tmp/only.md"}
	sp.mu.Unlock()
	sp.flush()
	sp.mu.Lock()
	sp.st.Entries = nil // force route recovery from a historical source
	sp.mu.Unlock()
	topic := topicDocID(older.Topic)
	file := "file:" + older.Files[0]
	check := func(id, want string) {
		t.Helper()
		var hash, entry string
		err := sp.db.QueryRow(`SELECT hash,json_extract(route_json,'$.entry') FROM search_docs WHERE doc_id=?`, id).Scan(&hash, &entry)
		cached, ok := sp.saved.search[id]
		if want == "" {
			if err != sql.ErrNoRows || ok {
				t.Fatalf("%s not evicted: err=%v cached=%v", id, err, ok)
			}
		} else if err != nil || entry != want || !ok || hash != cached || hash == "" {
			t.Fatalf("%s: want %s, got %s, db hash %q cache %q err=%v", id, want, entry, hash, cached, err)
		}
	}
	check(topic, latest.ID)
	check(file, latest.ID)
	chatDeleteHTTP(t, s, h, chatDeleteRequest{ID: latest.ID, Scope: "message"}, 200)
	check(topic, older.ID)
	check(file, older.ID)
	check("file:/tmp/only.md", "")
	chatDeleteHTTP(t, s, h, chatDeleteRequest{ID: older.ID, Scope: "message"}, 200)
	check(topic, "")
	check(file, "")
}

func TestDeleteChatLastRealMessageAndOrganizeResidualEventTopic(t *testing.T) {
	s, sp, h := newMemoryTestServer(t)
	sp.mu.Lock()
	realMsg := sp.addSilentEntryLocked("user", mainThread, "only real message in topic", "", "")
	realMsg.Topic = "EphemeralTopic"
	// Peer event IS indexed in search_docs, stressing deleteChatRows SQL recovery.
	residualEv := sp.addSilentEntryLocked("event", mainThread, "pal receipt on same topic", "peer:pal-1:ephem", "done")
	residualEv.At = realMsg.At.Add(time.Second)
	residualEv.Topic = "EphemeralTopic"
	// Non-main-thread entry and worker sharing the same topic name must not resurrect it.
	sideUser := sp.addSilentEntryLocked("user", "chat:side", "side thread note", "", "")
	sideUser.At = realMsg.At.Add(2 * time.Second)
	sideUser.Topic = "EphemeralTopic"
	sp.st.Workers["w-side-ephem"] = &Worker{
		Name:      "w-side-ephem",
		Thread:    "chat:side",
		Topic:     "EphemeralTopic",
		Task:      "side work",
		Status:    "done",
		CreatedAt: realMsg.At.Add(3 * time.Second),
	}

	// Positive control: a topic with two real main-thread entries plus a newer event.
	keepOlder := sp.addSilentEntryLocked("user", mainThread, "first real keep", "", "")
	keepOlder.Topic = "SurvivingTopic"
	keepNewer := sp.addSilentEntryLocked("calico", mainThread, "second real keep", "", "")
	keepNewer.At = keepOlder.At.Add(time.Second)
	keepNewer.Topic = "SurvivingTopic"
	keepEv := sp.addSilentEntryLocked("event", mainThread, "newer event keep", "peer:pal-1:keep", "done")
	keepEv.At = keepOlder.At.Add(2 * time.Second)
	keepEv.Topic = "SurvivingTopic"
	sp.mu.Unlock()
	sp.flush()

	// Delete the sole real message of EphemeralTopic.
	chatDeleteHTTP(t, s, h, chatDeleteRequest{ID: realMsg.ID, Scope: "message"}, 200)

	var ephemCnt int
	if err := sp.db.QueryRow(`SELECT COUNT(*) FROM search_docs WHERE doc_id='topic:ephemeraltopic'`).Scan(&ephemCnt); err != nil || ephemCnt != 0 {
		t.Fatalf("residual event/non-main items must not resurrect topic:ephemeraltopic, count=%d err=%v", ephemCnt, err)
	}
	sp.mu.Lock()
	_, ephemCached := sp.saved.search["topic:ephemeraltopic"]
	aggsCleared := sp.saved.topicAggs == nil
	sp.mu.Unlock()
	if ephemCached || !aggsCleared {
		t.Fatalf("expected evicted cache and cleared topicAggs after delete, cached=%v aggsCleared=%v", ephemCached, aggsCleared)
	}
	if res := sp.SearchScoped(mainThread, "EphemeralTopic", 10, searchScopeTopic, ""); res.Total != 0 {
		t.Fatalf("scope=topic search for deleted EphemeralTopic = %+v, want 0", res)
	}

	// Renaming the residual event/non-main topic via organizeTopics must stay consistent:
	// rows move to the new label, but NO 404 topic:* search doc is created.
	if _, err := sp.organizeTopics(context.Background(), topicOrganizeRequest{From: "EphemeralTopic", To: "RenamedResidual"}); err != nil {
		t.Fatalf("organizeTopics residual event topic: %v", err)
	}
	for _, id := range []string{"topic:ephemeraltopic", "topic:renamedresidual"} {
		var cnt int
		if err := sp.db.QueryRow(`SELECT COUNT(*) FROM search_docs WHERE doc_id=?`, id).Scan(&cnt); err != nil || cnt != 0 {
			t.Fatalf("%s must not exist after organizeTopics on residual event topic, count=%d err=%v", id, cnt, err)
		}
	}
	if got := loadEntryByID(sp.db, residualEv.ID); got == nil || got.Topic != "RenamedResidual" {
		t.Fatalf("residual event entry topic = %+v, want RenamedResidual", got)
	}
	if res := sp.SearchScoped(mainThread, "RenamedResidual", 10, searchScopeTopic, ""); res.Total != 0 {
		t.Fatalf("scope=topic search for RenamedResidual = %+v, want 0", res)
	}

	// Positive control: deleting keepNewer falls back to surviving real message keepOlder (not keepEv),
	// and organizeTopics preserves that valid route under the renamed topic.
	chatDeleteHTTP(t, s, h, chatDeleteRequest{ID: keepNewer.ID, Scope: "message"}, 200)
	var survivingRoute string
	if err := sp.db.QueryRow(`SELECT json_extract(route_json,'$.entry') FROM search_docs WHERE doc_id='topic:survivingtopic'`).Scan(&survivingRoute); err != nil || survivingRoute != keepOlder.ID {
		t.Fatalf("topic:survivingtopic route = %q err=%v, want %s", survivingRoute, err, keepOlder.ID)
	}
	if _, err := sp.organizeTopics(context.Background(), topicOrganizeRequest{From: "SurvivingTopic", To: "SurvivingRenamed"}); err != nil {
		t.Fatalf("organizeTopics surviving topic: %v", err)
	}
	var renamedRoute string
	if err := sp.db.QueryRow(`SELECT json_extract(route_json,'$.entry') FROM search_docs WHERE doc_id='topic:survivingrenamed'`).Scan(&renamedRoute); err != nil || renamedRoute != keepOlder.ID {
		t.Fatalf("topic:survivingrenamed route = %q err=%v, want %s", renamedRoute, err, keepOlder.ID)
	}
}
