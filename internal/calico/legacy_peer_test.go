package calico

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestPeerSearchIndexesPeerEventsReWhoAndUpgradesV1DB(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)

	// 1) Simulate an existing v1 database (search_index_v1="done") containing:
	//    - an unindexed historical peer event gray bar,
	//    - a Calico reply indexed without e.Re.Who,
	//    - a non-peer worker event that MUST stay excluded from chat search.
	at := time.Now().Add(-2 * time.Hour)
	peerEv := &Entry{
		ID: "e501", Role: "event", Thread: mainThread, Ref: "peer:linxia:release-sync", Tone: "info",
		Text: "林夏的边牧发来协查：接口字段切换", At: at,
	}
	calicoReWho := &Entry{
		ID: "e502", Role: "calico", Thread: mainThread, Ref: "peer:zhoumo:schema",
		Re:   &Quote{Entry: "e500", Who: "周末搭档狗友", Text: "[知会] 字段同步"},
		Text: "已核验本地配置，完全兼容无需改动。", At: at.Add(time.Minute),
	}
	workerChatterEv := &Entry{
		ID: "e503", Role: "event", Thread: mainThread, Ref: "worker-alpha", Tone: "info",
		Text: "worker-alpha 触发普通事件 林夏的边牧", At: at.Add(2 * time.Minute),
	}
	for _, e := range []*Entry{peerEv, calicoReWho, workerChatterEv} {
		raw, _ := json.Marshal(e)
		if _, err := db.Exec(`INSERT INTO entries(id,n,at,thread,data) VALUES(?,?,?,?,?)`,
			e.ID, idNum(e.ID), e.At.Unix(), e.Thread, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	// Mark legacy v1 backfill done and seed stale v1 doc for e502 without Re.Who.
	if _, err := db.Exec(`INSERT INTO kv(k,v) VALUES('search_index_v1','done')`); err != nil {
		t.Fatal(err)
	}
	staleDoc := searchDoc{
		DocID:     "entry:e502",
		Kind:      searchKindEntry,
		Body:      calicoReWho.Text,
		Meta:      calicoReWho.Ref,
		RouteJSON: `{"n":502,"role":"calico","scope":"chat","thread":"chat:main"}`,
		TS:        calicoReWho.At.UnixMilli(),
		Boost:     0.05,
	}.withHash()
	if err := upsertSearchDoc(db, staleDoc); err != nil {
		t.Fatal(err)
	}

	// 2) Startup backfill detects search_index_v2 is missing and upgrades existing rows.
	sp.startSearchBackfill()
	sp.waitForSearchBackfill()

	var marker string
	if err := db.QueryRow(`SELECT v FROM kv WHERE k=?`, searchBackfillMarker).Scan(&marker); err != nil || marker != "done" {
		t.Fatalf("expected %s=done after upgrade backfill, got %q err=%v", searchBackfillMarker, marker, err)
	}

	// 3) Searching pal name hits the peer event gray bar in scope=chat & scope=all,
	//    while excluding ordinary worker role=event chatter.
	for _, scope := range []string{"chat", "all"} {
		r := searchGET(t, call, "scope="+scope+"&q="+url.QueryEscape("林夏的边牧"))
		var hitIDs []string
		for _, h := range r.Results {
			hitIDs = append(hitIDs, h.ID)
		}
		if len(hitIDs) != 1 || hitIDs[0] != "e501" {
			t.Fatalf("scope=%s search for pal gray bar = %v, want [e501] only", scope, hitIDs)
		}
	}

	// 4) Searching quoted author (e.Re.Who) hits e502 even though e502.Text doesn't contain it.
	rWho := searchGET(t, call, "scope=chat&q="+url.QueryEscape("周末搭档狗友"))
	if rWho.Total != 1 || len(rWho.Results) != 1 || rWho.Results[0].ID != "e502" {
		t.Fatalf("search for e.Re.Who = %+v, want [e502]", rWho)
	}

	// 5) Live incremental peer event (unflushed) is immediately searchable too.
	sp.mu.Lock()
	livePeer := sp.addEntryLocked("event", mainThread, "小橘的边牧发来知会：线上回归全绿", "peer:xiaoju:release", "info")
	sp.mu.Unlock()
	rLive := searchGET(t, call, "scope=chat&q="+url.QueryEscape("小橘的边牧"))
	if rLive.Total != 1 || len(rLive.Results) != 1 || rLive.Results[0].ID != livePeer.ID {
		t.Fatalf("live peer event search = %+v, want [%s]", rLive, livePeer.ID)
	}
}

func TestPeerCrossTopicReuseAndMainThreadFallback(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)

	sp.mu.Lock()
	sp.routerWasAlive = true
	// Round 1 from peer:alice on topic-a, replied under --topic "版本核对".
	ev1 := sp.addEntryLocked("event", mainThread, "Alice 发来协查：核对 A", "peer:alice:topic-a", "info")
	t1 := sp.ingestLocked("peer:alice", "peer:alice:topic-a", "Alice", "round 1", "", "", "pm_a1")
	t1.Entry = ev1.ID
	t1.Status = "delivered"

	// Round 2 from SAME peer:alice on DIFFERENT topic_id (topic-b).
	ev2 := sp.addEntryLocked("event", mainThread, "Alice 发来回信：补充 B", "peer:alice:topic-b", "info")
	t2 := sp.ingestLocked("peer:alice", "peer:alice:topic-b", "Alice", "round 2", "", "", "pm_a2")
	t2.Entry = ev2.ID
	t2.Status = "delivered"

	// Trigger from a DIFFERENT peer:bob.
	evBob := sp.addEntryLocked("event", mainThread, "Bob 发来协查：另一件事", "peer:bob:topic-c", "info")
	tBob := sp.ingestLocked("peer:bob", "peer:bob:topic-c", "Bob", "bob ask", "", "", "pm_b1")
	tBob.Entry = evBob.ID
	tBob.Status = "delivered"
	sp.mu.Unlock()

	r1, w1 := sp.ReplyWithTopic(mainThread, "收到 Alice 的 A，正在核对。", t1.ID, nil, false, nil, SourceMeta{}, false, "版本核对")
	if r1 == nil || r1.Re == nil || r1.Ref != "peer:alice:topic-a" || w1 != "" {
		t.Fatalf("round 1 reply failed: r1=%+v warn=%q", r1, w1)
	}

	// Same peer (peer:alice:) across topic-b reusing "版本核对" MUST NOT strip --re or Ref!
	r2, w2 := sp.ReplyWithTopic(mainThread, "Alice 补充了 B，已一并核对。", t2.ID, nil, false, nil, SourceMeta{}, false, "版本核对")
	if r2 == nil || r2.Re == nil || r2.Ref != "peer:alice:topic-b" || w2 != "" {
		t.Fatalf("same-peer cross-topic_id reply must keep Re & Ref: r2=%+v warn=%q", r2, w2)
	}

	// Different peer (peer:bob:) MUST still conflict with Alice's existing --topic "版本核对".
	rBob, wBob := sp.ReplyWithTopic(mainThread, "Bob 来信。", tBob.ID, nil, false, nil, SourceMeta{}, false, "版本核对")
	if rBob == nil || rBob.Re != nil || rBob.Ref != "" || !strings.Contains(wBob, "conflicts with existing --topic") {
		t.Fatalf("different peer must still conflict with existing topic: rBob=%+v warn=%q", rBob, wBob)
	}

	// postReplyWithGrounding given a peer:* thread must fall back to chat:main while keeping Ref.
	rFallback, wFb := sp.ReplyWithTopic("peer:alice:topic-b", "兜底发回主会话。", t2.ID, []string{"确认", "暂不"}, false, nil, SourceMeta{}, false, "版本核对")
	if rFallback == nil || rFallback.Thread != mainThread || rFallback.Ref != "peer:alice:topic-b" || rFallback.Re == nil || wFb != "" {
		t.Fatalf("peer:* thread reply must fall back to chat:main: entry=%+v warn=%q", rFallback, wFb)
	}
}

func TestRetiredPeerSurface(t *testing.T) {
	t.Parallel()
	hub := newTestAPIHub(t, "owner")
	if cliCommands["peer"] != nil || strings.Contains(serveUsageHeader, " peer ") || strings.Contains(routerDoc, "peer send") {
		t.Fatal("retired command is still available or advertised")
	}
	for _, route := range []struct{ method, path string }{
		{"GET", "/api/super/peers"}, {"POST", "/api/super/peers/invite"},
		{"POST", "/api/super/peers/demo/send"}, {"GET", "/api/peer/ping"},
		{"GET", "/api/peer/poll"}, {"POST", "/api/peer/inbox"},
		{"POST", "/api/peer/pair/accept"}, {"POST", "/api/peer/card"},
	} {
		if r, _ := hub.doOwner(route.method, route.path, nil); r.StatusCode != 404 {
			t.Errorf("%s %s: got %d, want 404", route.method, route.path, r.StatusCode)
		}
	}
	for _, path := range []string{"/api/super", "/api/super/triggers"} {
		if r, raw := hub.doOwner("GET", path, nil); r.StatusCode != 200 || strings.Contains(string(raw), `"peers_summary"`) || strings.Contains(string(raw), `"peer_names"`) {
			t.Errorf("unexpected snapshot from %s (status %d)", path, r.StatusCode)
		}
	}
}

func TestRetiredPeerQueueStaysOffline(t *testing.T) {
	t.Parallel()
	hub := newTestAPIHub(t, "history")
	db := hub.sup.db
	var n int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('peers','peer_messages','peer_outbox','peer_blocklist')").Scan(&n); err != nil || n != 0 {
		t.Fatalf("new database created %d obsolete tables: %v", n, err)
	}
	for _, tr := range []*Trigger{
		{ID: "t1", Status: "queued", Source: "peer:alice", Thread: "peer:alice:a"},
		{ID: "t2", Status: "queued", Source: "chat", Thread: mainThread},
	} {
		if _, err := db.Exec(insertTriggerSQL, tr.ID, idNum(tr.ID), time.Now().Unix(), tr.Status, tr.Source, tr.Thread, mustJSON(t, tr)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(upsertThreadSQL, tr.Thread, time.Now().Unix(), mustJSON(t, &Thread{ID: tr.Thread})); err != nil {
			t.Fatal(err)
		}
	}
	st, err := loadState(db, hub.dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Triggers) != 1 || st.Triggers[0].ID != "t2" || st.Threads[mainThread] == nil || st.Threads["peer:alice:a"] != nil {
		t.Fatalf("unexpected live queue after restart: %+v, %+v", st.Triggers, st.Threads)
	}
	if err := db.QueryRow("SELECT count(*) FROM triggers WHERE id='t1'").Scan(&n); err != nil || n != 1 {
		t.Fatalf("legacy record lost: %d, %v", n, err)
	}
}

func TestRetiredPeerApprovalIsReadOnly(t *testing.T) {
	t.Parallel()
	hub := newTestAPIHub(t, "history")
	sp := hub.sup
	sp.mu.Lock()
	e := sp.addEntryLocked("calico", mainThread, "发回草稿？", "", "")
	e.ApprovalAction, e.Options = "peer_send", []string{"发送", "取消"}
	pending := sp.pendingLocked(time.Now())
	sp.mu.Unlock()
	if len(pending) != 0 {
		t.Fatalf("unexpected pending action: %+v", pending)
	}
	if r, _ := hub.doOwner("POST", "/api/super/say", map[string]any{
		"re": e.ID, "pick": true, "text": "发送",
	}); r.StatusCode != 410 {
		t.Fatalf("stale approval click: got HTTP %d", r.StatusCode)
	}
	sink := &managerSink{mgr: sp.integrations, kind: feishuKind}
	if err := sink.EmitHuman(t.Context(), HumanEvent{
		ReEntryID: e.ID, DedupKey: "old-pick", Text: "发送", Pick: true, cardAction: true,
	}); err != nil {
		t.Fatal(err)
	}
	sp.mu.Lock()
	defer sp.mu.Unlock()
	saved := sp.findEntryLocked(e.ID)
	if saved == nil || saved.Text != "发回草稿？" || saved.Pick != nil || len(sp.st.Triggers) != 0 {
		t.Fatalf("stale action changed history or created a trigger: %+v, %+v", saved, sp.st.Triggers)
	}
}
