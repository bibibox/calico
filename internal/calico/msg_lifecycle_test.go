package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestMsgLifecyclePerEntryAccountingPartialBatch(t *testing.T) {
	ctx := context.Background()

	t.Run("partial reply on clean turn closes answered entry and marks remaining entry silent_ack", func(t *testing.T) {
		srv, sp, _, _ := newRouterAckTestEnv(t, "claude", "idle", "❯ \n", true)
		base := time.Now().Add(-15 * time.Second)

		sp.mu.Lock()
		eA := sp.addEntryLocked("user", mainThread, "先看下第一个问题", "", "")
		eA.At = base
		tA := sp.ingestLocked("chat", mainThread, "you", eA.Text, "", routerName, eA.ID)
		tA.At = base
		tA.Status = "delivered"

		eB := sp.addEntryLocked("user", mainThread, "另外记一下明天早会改到十点", "", "")
		eB.At = base.Add(1 * time.Second)
		tB := sp.ingestLocked("chat", mainThread, "you", eB.Text, "", routerName, eB.ID)
		tB.At = base.Add(1 * time.Second)
		tB.Status = "delivered"

		sp.routerAskedAt = base.Add(2 * time.Second)
		sp.routerAskedChat = true
		sp.routerTurnTriggers = []string{tA.ID, tB.ID}
		sp.routerTurnDeliverAfter = map[string]int64{
			tA.ID: idNum(eA.ID),
			tB.ID: idNum(eB.ID),
		}
		sp.routerPendingAck = nil

		// Calico replies explicitly ONLY to eA (--re eA).
		eReply := sp.addEntryReplyLocked("calico", mainThread, "第一个问题已经定位好了。", "", "", &Quote{Entry: eA.ID, Who: "你", Text: eA.Text}, nil, false)
		eReply.At = base.Add(4 * time.Second)
		sp.mu.Unlock()

		sp.routerSettled(ctx, "r1:p1")

		liveIdle := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "idle"},
		}
		v := srv.superStateWithLive(liveIdle)

		sp.mu.Lock()
		aAck, bAck := eA.SilentAck, eB.SilentAck
		sp.mu.Unlock()

		if aAck {
			t.Fatalf("answered entry %s must NOT be marked SilentAck", eA.ID)
		}
		if !bAck {
			t.Fatalf("unanswered sibling entry %s in partial batch must be marked SilentAck on clean settle", eB.ID)
		}
		if v.Router.SilentAck == nil || len(v.Router.SilentAck.Entries) != 1 || v.Router.SilentAck.Entries[0] != eB.ID {
			t.Fatalf("Router.SilentAck = %+v, want entries=[%s]", v.Router.SilentAck, eB.ID)
		}
		if len(v.MsgStates) != 0 {
			t.Fatalf("cleanly settled batch must leave MsgStates empty, got %+v", v.MsgStates)
		}
	})

	t.Run("partial reply followed by permanent error marks only unanswered sibling as missed", func(t *testing.T) {
		// Non-auth permanent error screen (e.g. quota/billing) so routerSettled does not silently absorb.
		srv, sp, _, _ := newRouterAckTestEnv(t, "claude", "idle", "Error: insufficient credit balance to continue.\n❯ \n", true)
		base := time.Now().Add(-15 * time.Second)

		sp.mu.Lock()
		eA := sp.addEntryLocked("user", mainThread, "先看第一项", "", "")
		eA.At = base
		tA := sp.ingestLocked("chat", mainThread, "you", eA.Text, "", routerName, eA.ID)
		tA.At = base
		tA.Status = "delivered"

		eB := sp.addEntryLocked("user", mainThread, "再顺手看第二项", "", "")
		eB.At = base.Add(1 * time.Second)
		tB := sp.ingestLocked("chat", mainThread, "you", eB.Text, "", routerName, eB.ID)
		tB.At = base.Add(1 * time.Second)
		tB.Status = "delivered"

		sp.routerAskedAt = base.Add(2 * time.Second)
		sp.routerAskedChat = true
		sp.routerTurnTriggers = []string{tA.ID, tB.ID}
		sp.routerTurnDeliverAfter = map[string]int64{
			tA.ID: idNum(eA.ID),
			tB.ID: idNum(eB.ID),
		}
		sp.routerPendingAck = nil

		// Calico only managed to answer eA before hitting permanent error.
		eReply := sp.addEntryReplyLocked("calico", mainThread, "第一项已处理。", "", "", &Quote{Entry: eA.ID, Who: "你", Text: eA.Text}, nil, false)
		eReply.At = base.Add(4 * time.Second)
		sp.mu.Unlock()

		sp.routerSettled(ctx, "r1:p1")

		liveIdle := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "idle"},
		}
		v := srv.superStateWithLive(liveIdle)
		if _, ok := v.MsgStates[eA.ID]; ok {
			t.Fatalf("answered entry %s must not appear in MsgStates, got %+v", eA.ID, v.MsgStates[eA.ID])
		}
		stB, ok := v.MsgStates[eB.ID]
		if !ok || stB.State != "missed" {
			t.Fatalf("unanswered sibling %s MsgState = %+v (ok=%v), want state=missed", eB.ID, stB, ok)
		}
	})

	t.Run("mixed worker report and human message batch never swallows human entry", func(t *testing.T) {
		srv, sp, _, _ := newRouterAckTestEnv(t, "claude", "idle", "❯ \n", true)
		base := time.Now().Add(-15 * time.Second)

		sp.mu.Lock()
		eEv := sp.addEntryLocked("event", mainThread, "worker-a 汇报完成", "worker-a", "")
		eEv.At = base
		tWorker := sp.ingestLocked("worker", mainThread, "worker-a", "构建通过", "worker-a", routerName, eEv.ID)
		tWorker.At = base
		tWorker.Status = "delivered"

		eHuman := sp.addEntryLocked("user", mainThread, "帮我看看测试报告里那条警告", "", "")
		eHuman.At = base.Add(1 * time.Second)
		tHuman := sp.ingestLocked("chat", mainThread, "you", eHuman.Text, "", routerName, eHuman.ID)
		tHuman.At = base.Add(1 * time.Second)
		tHuman.Status = "delivered"

		sp.routerAskedAt = base.Add(2 * time.Second)
		sp.routerAskedChat = true
		sp.routerTurnTriggers = []string{tWorker.ID, tHuman.ID}
		sp.routerTurnDeliverAfter = map[string]int64{
			tWorker.ID: idNum(eEv.ID),
			tHuman.ID:  idNum(eHuman.ID),
		}
		sp.routerPendingAck = nil

		// Calico only replies about worker-a (explicitly referencing worker-a's event), never answering eHuman.
		eReply := sp.addEntryReplyLocked("calico", mainThread, "worker-a 的构建已通过。", "", "", &Quote{Worker: "worker-a", Entry: eEv.ID, Who: "worker-a", Text: eEv.Text}, nil, false)
		eReply.At = base.Add(4 * time.Second)
		sp.mu.Unlock()

		sp.routerSettled(ctx, "r1:p1")

		liveIdle := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "idle"},
		}
		v := srv.superStateWithLive(liveIdle)
		sp.mu.Lock()
		humanAck := eHuman.SilentAck
		sp.mu.Unlock()
		if !humanAck {
			t.Fatalf("human entry %s in mixed batch must not be swallowed by worker-only reply; want SilentAck=true", eHuman.ID)
		}
		if v.Router.SilentAck == nil || len(v.Router.SilentAck.Entries) != 1 || v.Router.SilentAck.Entries[0] != eHuman.ID {
			t.Fatalf("Router.SilentAck = %+v, want entries=[%s]", v.Router.SilentAck, eHuman.ID)
		}
	})
}

func TestMsgLifecycleCrashRetryAndRestartRecovery(t *testing.T) {
	ctx := context.Background()

	t.Run("unexpected router pane crash mid-turn marks unanswered human message missed", func(t *testing.T) {
		srv, sp, _, _ := newRouterAckTestEnv(t, "claude", "working", "thinking...\n", true)
		base := time.Now().Add(-10 * time.Second)

		sp.mu.Lock()
		e1 := sp.addEntryLocked("user", mainThread, "整理一下本周改动", "", "")
		e1.At = base
		t1 := sp.ingestLocked("chat", mainThread, "you", e1.Text, "", routerName, e1.ID)
		t1.At = base
		t1.Status = "delivered"
		sp.routerAskedAt = base.Add(1 * time.Second)
		sp.routerAskedChat = true
		sp.routerTurnTriggers = []string{t1.ID}
		sp.routerTurnDeliverAfter = map[string]int64{t1.ID: idNum(e1.ID)}
		sp.saveActiveTurnCheckpointLocked()

		// Router pane disappears unexpectedly while local herdr is healthy.
		sp.mu.Unlock()
		sp.reconcileRouterPresence(ctx, nil, true, time.Now())

		v := srv.superStateWithLive(map[string]liveAgent{})
		st, ok := v.MsgStates[e1.ID]
		if !ok || st.State != "missed" || st.Reason != "interrupted" {
			t.Fatalf("crashed turn MsgState[%s] = %+v (ok=%v), want state=missed reason=interrupted", e1.ID, st, ok)
		}
	})

	t.Run("retry exhaustion marks unanswered human message missed", func(t *testing.T) {
		srv, sp, _, _ := newRouterAckTestEnv(t, "claude", "idle", "API Error: 529 overloaded_error\n❯ \n", true)
		base := time.Now().Add(-20 * time.Second)

		sp.mu.Lock()
		e1 := sp.addEntryLocked("user", mainThread, "跑一下回归测试", "", "")
		e1.At = base
		t1 := sp.ingestLocked("chat", mainThread, "you", e1.Text, "", routerName, e1.ID)
		t1.At = base
		t1.Status = "delivered"
		sp.routerAskedAt = base.Add(1 * time.Second)
		sp.routerAskedChat = true
		sp.routerTurnTriggers = []string{t1.ID}
		sp.routerTurnDeliverAfter = map[string]int64{t1.ID: idNum(e1.ID)}
		sp.routerRetries = len(routerRetryWait) // retries already exhausted
		sp.routerPendingAck = nil
		sp.mu.Unlock()

		sp.routerSettled(ctx, "r1:p1")

		liveIdle := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "idle"},
		}
		v := srv.superStateWithLive(liveIdle)
		st, ok := v.MsgStates[e1.ID]
		if !ok || st.State != "missed" || st.Reason != "error" {
			t.Fatalf("retry-exhausted MsgState[%s] = %+v (ok=%v), want state=missed reason=error", e1.ID, st, ok)
		}
	})

	t.Run("hub restart drop restores checkpoint, reconciles to missed(restart), and persists across reload", func(t *testing.T) {
		dir := t.TempDir()
		srv1 := &Server{home: dir}
		sp1, err := newSuper(srv1, dir)
		if err != nil {
			t.Fatalf("newSuper(1): %v", err)
		}
		srv1.sup = sp1
		base := time.Now().Add(-15 * time.Second)

		sp1.mu.Lock()
		e1 := sp1.addEntryLocked("user", mainThread, "帮我核对一下配置", "", "")
		e1.At = base
		t1 := sp1.ingestLocked("chat", mainThread, "you", e1.Text, "", routerName, e1.ID)
		t1.At = base
		t1.Status = "delivered"
		sp1.routerAskedAt = base.Add(1 * time.Second)
		sp1.routerAskedChat = true
		sp1.routerTurnTriggers = []string{t1.ID}
		sp1.routerTurnDeliverAfter = map[string]int64{t1.ID: idNum(e1.ID)}
		sp1.routerTurnPane = "r1:p1"
		sp1.routerTurnSession = "sess-before-restart"
		sp1.saveActiveTurnCheckpointLocked()
		sp1.mu.Unlock()
		sp1.flush()
		_ = sp1.db.Close()

		// Simulate Hub restart #1: router pane is gone.
		srv2 := &Server{home: dir}
		sp2, err := newSuper(srv2, dir)
		if err != nil {
			t.Fatalf("newSuper(2): %v", err)
		}
		srv2.sup = sp2

		// Even before the first tick runs, snapshot honestly reports missed(restart).
		vPreTick := srv2.superStateWithLive(map[string]liveAgent{})
		if st := vPreTick.MsgStates[e1.ID]; st.State != "missed" || st.Reason != "restart" {
			t.Fatalf("pre-tick restored MsgState[%s] = %+v, want missed(restart)", e1.ID, st)
		}

		// First presence tick reconciles checkpoint into persisted kv['router_missed_entries'].
		sp2.reconcileRouterPresence(ctx, nil, true, time.Now())
		_ = sp2.db.Close()

		// Simulate Hub restart #2: missed state survives reload from SQLite.
		srv3 := &Server{home: dir}
		sp3, err := newSuper(srv3, dir)
		if err != nil {
			t.Fatalf("newSuper(3): %v", err)
		}
		defer func() { _ = sp3.db.Close() }()
		srv3.sup = sp3

		vReloaded := srv3.superStateWithLive(map[string]liveAgent{})
		if st := vReloaded.MsgStates[e1.ID]; st.State != "missed" || st.Reason != "restart" {
			t.Fatalf("reloaded MsgState[%s] = %+v, want persisted missed(restart)", e1.ID, st)
		}
	})
}

func TestMsgLifecycleSnapshotStatesAndOffWindowTopics(t *testing.T) {
	srv, sp, _, _ := newRouterAckTestEnv(t, "claude", "working", "working...\n", true)
	base := time.Now().Add(-30 * time.Second)

	sp.mu.Lock()
	// 1. Historical replied message -> must NEVER appear in MsgStates.
	eDone := sp.addEntryLocked("user", mainThread, "历史已完成消息", "", "")
	eDone.At = base.Add(-20 * time.Second)
	eDoneReply := sp.addEntryReplyLocked("calico", mainThread, "已经回复过了。", "", "", &Quote{Entry: eDone.ID, Who: "你", Text: eDone.Text}, nil, false)
	eDoneReply.At = base.Add(-19 * time.Second)

	// 2. Active processing message inside an explicit topic.
	eTopicRoot := sp.addEntryLocked("user", mainThread, "排查同步延迟", "", "")
	eTopicRoot.Topic = "同步链路排查"
	eTopicRoot.At = base.Add(-12 * time.Second)
	eTopicReply := sp.addEntryReplyLocked("calico", mainThread, "我先查一下日志。", "", "", &Quote{Entry: eTopicRoot.ID, Who: "你", Text: eTopicRoot.Text}, nil, false)
	eTopicReply.Topic = "同步链路排查"
	eTopicReply.At = base.Add(-11 * time.Second)
	eProc := sp.addEntryReplyLocked("user", mainThread, "顺便看看重连次数", "", "", &Quote{Entry: eTopicReply.ID, Who: "Calico", Text: eTopicReply.Text}, nil, false)
	eProc.Topic = "同步链路排查"
	eProc.At = base.Add(-5 * time.Second)
	tProc := sp.ingestLocked("chat", mainThread, "you", eProc.Text, "", routerName, eProc.ID)
	tProc.At = eProc.At
	tProc.Status = "delivered"

	// Push 65 newer filler entries so eTopicRoot/eProc spill off the default 60-entry live window.
	for i := 0; i < 65; i++ {
		f := sp.addEntryLocked("calico", mainThread, "历史归档记录", "", "")
		f.At = base.Add(-10 * time.Second).Add(time.Duration(i) * 10 * time.Millisecond)
	}

	// 3. Queued message waiting behind active turn.
	eQueued := sp.addEntryLocked("user", mainThread, "下一条排队中的消息", "", "")
	eQueued.At = base.Add(-2 * time.Second)
	tQueued := sp.ingestLocked("chat", mainThread, "you", eQueued.Text, "", routerName, eQueued.ID)
	tQueued.At = eQueued.At
	tQueued.Status = "queued"

	// 4. Previously missed message.
	eMissed := sp.addEntryLocked("user", mainThread, "之前中断未接住的消息", "", "")
	eMissed.At = base.Add(-8 * time.Second)
	sp.routerMissed = map[string]missedHumanEntry{
		eMissed.ID: {EntryID: eMissed.ID, Reason: "interrupted", At: base.Add(-7 * time.Second)},
	}
	sp.routerMissedLoaded = true

	sp.routerAskedAt = base.Add(-4 * time.Second)
	sp.routerAskedChat = true
	sp.routerTurnTriggers = []string{tProc.ID}
	sp.routerTurnDeliverAfter = map[string]int64{tProc.ID: idNum(eProc.ID)}
	sp.mu.Unlock()

	liveWorking := map[string]liveAgent{
		routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "working"},
	}
	v := srv.superStateWithLive(liveWorking)
	if _, ok := v.MsgStates[eDone.ID]; ok {
		t.Fatalf("replied historical entry %s must be omitted from MsgStates, got %+v", eDone.ID, v.MsgStates[eDone.ID])
	}
	if st := v.MsgStates[eProc.ID]; st.State != "processing" || st.Reason != "" {
		t.Fatalf("MsgStates[%s] = %+v, want processing", eProc.ID, st)
	}
	if st := v.MsgStates[eQueued.ID]; st.State != "queued" || st.Reason != "" {
		t.Fatalf("MsgStates[%s] = %+v, want queued", eQueued.ID, st)
	}
	if st := v.MsgStates[eMissed.ID]; st.State != "missed" || st.Reason != "interrupted" {
		t.Fatalf("MsgStates[%s] = %+v, want missed(interrupted)", eMissed.ID, st)
	}
	foundBusyTopic := false
	for _, tp := range v.Topics {
		if tp.RootID == eTopicRoot.ID && tp.RouterBusy {
			foundBusyTopic = true
			break
		}
	}
	if !foundBusyTopic {
		t.Fatalf("expected SuperTopicView for %s to have RouterBusy=true, topics=%+v", eTopicRoot.ID, v.Topics)
	}

	// Verify retrying reason on processing: both during backoff wait (idle + routerRetrying)
	// and while the retry attempt itself is running (working + routerRetries > 0).
	liveIdle := map[string]liveAgent{
		routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "idle"},
	}
	sp.mu.Lock()
	sp.routerRetrying = true
	sp.mu.Unlock()
	vRetryBackoff := srv.superStateWithLive(liveIdle)
	if st := vRetryBackoff.MsgStates[eProc.ID]; st.State != "processing" || st.Reason != "retrying" {
		t.Fatalf("backoff retrying MsgStates[%s] = %+v, want processing(retrying)", eProc.ID, st)
	}
	sp.mu.Lock()
	sp.routerRetrying = false
	sp.routerRetries = 1
	sp.mu.Unlock()
	vRetryActive := srv.superStateWithLive(liveWorking)
	if st := vRetryActive.MsgStates[eProc.ID]; st.State != "processing" || st.Reason != "retrying" {
		t.Fatalf("active retrying MsgStates[%s] = %+v, want processing(retrying)", eProc.ID, st)
	}
	sp.mu.Lock()
	sp.routerRetries = 0
	sp.mu.Unlock()

	// Verify queued reasons: paused, rotating, auth.
	sp.mu.Lock()
	sp.st.Settings.Paused = true
	sp.mu.Unlock()
	if st := srv.superStateWithLive(liveWorking).MsgStates[eQueued.ID]; st.State != "queued" || st.Reason != "paused" {
		t.Fatalf("paused MsgStates[%s] = %+v, want queued(paused)", eQueued.ID, st)
	}

	sp.mu.Lock()
	sp.st.Settings.Paused = false
	sp.handover = &handover{}
	sp.mu.Unlock()
	if st := srv.superStateWithLive(liveWorking).MsgStates[eQueued.ID]; st.State != "queued" || st.Reason != "rotating" {
		t.Fatalf("rotating MsgStates[%s] = %+v, want queued(rotating)", eQueued.ID, st)
	}

	sp.mu.Lock()
	sp.handover = nil
	sp.routerErr = &RouterErrorView{Code: "auth", At: time.Now()}
	sp.mu.Unlock()
	if st := srv.superStateWithLive(liveWorking).MsgStates[eQueued.ID]; st.State != "queued" || st.Reason != "auth" {
		t.Fatalf("auth MsgStates[%s] = %+v, want queued(auth)", eQueued.ID, st)
	}
}

func TestMsgLifecycleResendIdempotentAndConcurrent(t *testing.T) {
	srv, sp, _, _ := newRouterAckTestEnv(t, "claude", "idle", "❯ \n", true)
	base := time.Now().Add(-10 * time.Second)

	sp.mu.Lock()
	e1 := sp.addEntryLocked("user", mainThread, "重新投递这一条", "", "")
	e1.At = base
	tOrig := sp.ingestLocked("chat", mainThread, "you", e1.Text, "", routerName, e1.ID)
	tOrig.At = base
	tOrig.Status = "delivered"
	sp.routerMissed = map[string]missedHumanEntry{
		e1.ID: {EntryID: e1.ID, TriggerID: tOrig.ID, Reason: "interrupted", At: base.Add(2 * time.Second)},
	}
	sp.routerMissedLoaded = true
	entriesBefore := len(sp.st.Entries)
	sp.mu.Unlock()

	const workers = 8
	type respBody struct {
		OK            bool   `json:"ok"`
		EntryID       string `json:"entry_id"`
		Trigger       string `json:"trigger"`
		State         string `json:"state"`
		AlreadyActive bool   `json:"already_active"`
	}
	results := make([]respBody, workers)
	codes := make([]int, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			payload, _ := json.Marshal(map[string]string{"entry_id": e1.ID})
			req := httptest.NewRequest(http.MethodPost, "/api/super/resend", bytes.NewReader(payload))
			rec := httptest.NewRecorder()
			srv.superResend(rec, req)
			codes[idx] = rec.Code
			_ = json.Unmarshal(rec.Body.Bytes(), &results[idx])
		}(i)
	}
	close(start)
	wg.Wait()

	freshCount := 0
	alreadyCount := 0
	var canonicalTrig string
	for i := 0; i < workers; i++ {
		if codes[i] != http.StatusOK || !results[i].OK {
			t.Fatalf("resend[%d] status=%d body=%+v, want 200 ok", i, codes[i], results[i])
		}
		if results[i].Trigger == "" || results[i].Trigger == tOrig.ID {
			t.Fatalf("resend[%d] must allocate fresh trigger id != %q, got %q", i, tOrig.ID, results[i].Trigger)
		}
		if canonicalTrig == "" {
			canonicalTrig = results[i].Trigger
		} else if results[i].Trigger != canonicalTrig {
			t.Fatalf("concurrent resends created multiple triggers: %q vs %q", canonicalTrig, results[i].Trigger)
		}
		if results[i].AlreadyActive {
			alreadyCount++
		} else {
			freshCount++
		}
	}
	if freshCount != 1 || alreadyCount != workers-1 {
		t.Fatalf("concurrent resend fresh=%d already_active=%d, want 1 and %d", freshCount, alreadyCount, workers-1)
	}

	sp.mu.Lock()
	entriesAfter := len(sp.st.Entries)
	queuedMatches := 0
	var newTrig *Trigger
	for _, tr := range sp.st.Triggers {
		if tr != nil && tr.Status == "queued" && chatTriggerEntryID(tr) == e1.ID {
			queuedMatches++
			newTrig = tr
		}
	}
	sp.mu.Unlock()

	if entriesAfter != entriesBefore {
		t.Fatalf("resend must not create duplicate chat bubble: entries %d -> %d", entriesBefore, entriesAfter)
	}
	if queuedMatches != 1 || newTrig == nil || !newTrig.Immediate {
		t.Fatalf("expected exactly 1 immediate queued trigger for %s, got count=%d trig=%+v", e1.ID, queuedMatches, newTrig)
	}

	liveIdle := map[string]liveAgent{
		routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "idle"},
	}
	v := srv.superStateWithLive(liveIdle)
	if st := v.MsgStates[e1.ID]; st.State != "queued" {
		t.Fatalf("MsgStates[%s] after resend = %+v, want queued", e1.ID, st)
	}

	// Resending while actively processing is also idempotent and reports state=processing.
	sp.mu.Lock()
	newTrig.Status = "delivered"
	sp.routerAskedAt = time.Now()
	sp.routerAskedChat = true
	sp.routerTurnTriggers = []string{newTrig.ID}
	sp.mu.Unlock()

	payload, _ := json.Marshal(map[string]string{"entry_id": e1.ID})
	req := httptest.NewRequest(http.MethodPost, "/api/super/resend", bytes.NewReader(payload))
	rec := httptest.NewRecorder()
	srv.superResend(rec, req)
	var procResp respBody
	_ = json.Unmarshal(rec.Body.Bytes(), &procResp)
	if rec.Code != http.StatusOK || !procResp.AlreadyActive || procResp.State != "processing" {
		t.Fatalf("resend during processing = %d %+v, want 200 already_active=true state=processing", rec.Code, procResp)
	}

	// Bad / missing entry_id error status checks.
	recBad := httptest.NewRecorder()
	srv.superResend(recBad, httptest.NewRequest(http.MethodPost, "/api/super/resend", bytes.NewBufferString(`{"entry_id":"bad!"}`)))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("invalid entry_id status = %d, want 400", recBad.Code)
	}
	recMiss := httptest.NewRecorder()
	srv.superResend(recMiss, httptest.NewRequest(http.MethodPost, "/api/super/resend", bytes.NewBufferString(`{"entry_id":"e999"}`)))
	if recMiss.Code != http.StatusNotFound {
		t.Fatalf("unknown entry_id status = %d, want 404", recMiss.Code)
	}
}

func TestMsgLifecycleAskReplyAndUnpauseWake(t *testing.T) {
	srv, sp, _, _ := newRouterAckTestEnv(t, "claude", "idle", "❯ \n", true)
	base := time.Now().Add(-10 * time.Second)

	sp.mu.Lock()
	e1 := sp.addEntryLocked("user", mainThread, "刚才那条顺便给个确认吧", "", "")
	e1.At = base
	e1.SilentAck = true
	e2 := sp.addEntryLocked("user", mainThread, "未静默消化的普通消息", "", "")
	e2.At = base.Add(1 * time.Second)
	entriesBefore := len(sp.st.Entries)
	sp.mu.Unlock()

	// Non-silent-ack entry returns 409 Conflict.
	recConflict := httptest.NewRecorder()
	p2, _ := json.Marshal(map[string]string{"entry_id": e2.ID})
	srv.superAskReply(recConflict, httptest.NewRequest(http.MethodPost, "/api/super/ask-reply", bytes.NewReader(p2)))
	if recConflict.Code != http.StatusConflict {
		t.Fatalf("ask-reply on non-silent-ack entry status = %d, want 409", recConflict.Code)
	}

	// Concurrent ask-reply on silent-ack entry enqueues exactly 1 zero-bubble nudge.
	const n = 4
	type askResp struct {
		OK            bool   `json:"ok"`
		Trigger       string `json:"trigger"`
		State         string `json:"state"`
		AlreadyActive bool   `json:"already_active"`
	}
	resps := make([]askResp, n)
	codes := make([]int, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			p1, _ := json.Marshal(map[string]string{"entry_id": e1.ID})
			rec := httptest.NewRecorder()
			srv.superAskReply(rec, httptest.NewRequest(http.MethodPost, "/api/super/ask-reply", bytes.NewReader(p1)))
			codes[idx] = rec.Code
			_ = json.Unmarshal(rec.Body.Bytes(), &resps[idx])
		}(i)
	}
	close(start)
	wg.Wait()

	fresh := 0
	for i := 0; i < n; i++ {
		if codes[i] != http.StatusOK || !resps[i].OK {
			t.Fatalf("ask-reply[%d] status=%d body=%+v, want 200 ok", i, codes[i], resps[i])
		}
		if !resps[i].AlreadyActive {
			fresh++
		}
	}
	if fresh != 1 {
		t.Fatalf("expected exactly 1 fresh ask-reply nudge, got %d", fresh)
	}

	sp.mu.Lock()
	stillAck := e1.SilentAck
	entriesAfter := len(sp.st.Entries)
	// Pause delivery and verify unpause via /api/super/settings wakes router and clears paused reason.
	sp.st.Settings.Paused = true
	if sp.routerWakeCh == nil {
		sp.routerWakeCh = make(chan struct{}, 1)
	}
	// Drain any buffered wake signal before testing unpause wake.
	select {
	case <-sp.routerWakeCh:
	default:
	}
	sp.mu.Unlock()

	if stillAck {
		t.Fatalf("expected e1.SilentAck cleared after ask-reply")
	}
	if entriesAfter != entriesBefore {
		t.Fatalf("ask-reply must not create duplicate bubble: entries %d -> %d", entriesBefore, entriesAfter)
	}

	liveIdle := map[string]liveAgent{
		routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "idle"},
	}
	if st := srv.superStateWithLive(liveIdle).MsgStates[e1.ID]; st.State != "queued" || st.Reason != "paused" {
		t.Fatalf("paused ask-reply MsgStates[%s] = %+v, want queued(paused)", e1.ID, st)
	}

	// Unpause via HTTP settings endpoint.
	sp.mu.Lock()
	nextSet := sp.st.Settings
	nextSet.Paused = false
	sp.mu.Unlock()
	bodyBytes, _ := json.Marshal(map[string]any{"settings": nextSet})
	recUnpause := httptest.NewRecorder()
	srv.superSaveSettings(recUnpause, httptest.NewRequest(http.MethodPost, "/api/super/settings", bytes.NewReader(bodyBytes)))
	if recUnpause.Code != http.StatusOK {
		t.Fatalf("superSaveSettings unpause status = %d body=%s", recUnpause.Code, recUnpause.Body.String())
	}
	select {
	case <-sp.routerWakeCh:
	case <-time.After(200 * time.Millisecond):
		t.Fatalf("expected routerWakeCh signal on unpause")
	}
	if st := srv.superStateWithLive(liveIdle).MsgStates[e1.ID]; st.State != "queued" || st.Reason != "" {
		t.Fatalf("unpaused MsgStates[%s] = %+v, want queued(reason='')", e1.ID, st)
	}
}

func TestWebMsgPendingStateMicroIndicators(t *testing.T) {
	t.Parallel()
	requireNode(t)

	script := `
const fs = require("fs");
const vm = require("vm");
const topicFixture = require(process.env.CALICO_TOPIC_TEST_HELPER);
const assert = require("assert/strict");

const webBundle = require("./scripts/web-bundle.cjs");
const appSrc = webBundle.readWebAppJS();
const cssSrc = webBundle.readWebAppCSS();
const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const cacheSrc = fs.readFileSync("web/cache.js", "utf8");

function createEnv() {
  let fakeNow = Date.parse("2026-12-06T10:00:00.000Z");
  let timerSeq = 1;
  let rafSeq = 1;
  const timers = new Map();
  let rafQueue = [];
  const docClickListeners = [];
  const apiCalls = [];

  function escAttr(s) {
    return String(s || "").replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
  }
  function decodeAttr(s) {
    return String(s || "").replace(/&quot;/g, '"').replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&amp;/g, "&");
  }
  function makeClassList(el) {
    const set = new Set();
    const sync = () => { el._className = [...set].join(" "); };
    return {
      _setFromString(s) { set.clear(); for (const c of String(s || "").trim().split(/\s+/)) if (c) set.add(c); sync(); },
      add: (...cs) => { for (const c of cs) if (c) set.add(c); sync(); },
      remove: (...cs) => { for (const c of cs) if (c) set.delete(c); sync(); },
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); sync(); return on; },
      contains: (c) => set.has(c),
      [Symbol.iterator]: () => set.values(),
      toString: () => [...set].join(" "),
    };
  }
  function parseHtmlInto(parent, html) {
    parent.children = [];
    parent._textOnly = "";
    const src = String(html || "");
    const tokRe = /(<\/?[a-zA-Z][a-zA-Z0-9-]*(?:[^>"']|"[^"]*"|'[^']*')*\/?>)|([^<]+)/g;
    const stack = [parent];
    let m;
    while ((m = tokRe.exec(src))) {
      if (m[2] !== undefined) {
        const cur = stack[stack.length - 1];
        if (cur && cur.children.length === 0) cur._textOnly = (cur._textOnly || "") + m[2];
        continue;
      }
      const full = m[1];
      const hm = full.match(/^<(\/?)([a-zA-Z][a-zA-Z0-9-]*)([\s\S]*?)(\/?)>$/);
      if (!hm) continue;
      const isClose = hm[1] === "/";
      const tag = hm[2].toUpperCase();
      const attrStr = hm[3] || "";
      const isSelfClose = hm[4] === "/" || tag === "IMG" || tag === "INPUT" || tag === "BR" || tag === "HR" || tag === "PATH" || tag === "ELLIPSE" || tag === "CIRCLE";
      if (isClose) {
        if (stack.length > 1) stack.pop();
        continue;
      }
      const node = makeEl("", tag);
      const attrRe = /([a-zA-Z0-9:-]+)(?:="([^"]*)")?/g;
      let am;
      while ((am = attrRe.exec(attrStr))) {
        const k = am[1];
        const v = am[2] !== undefined ? decodeAttr(am[2]) : "";
        node.setAttribute(k, v);
        if (k === "disabled") node.disabled = true;
      }
      stack[stack.length - 1].appendChild(node);
      if (!isSelfClose) stack.push(node);
    }
  }
  function matchesSimple(node, sel) {
    if (!node || !sel) return false;
    for (const rawPart of sel.split(",")) {
      const part = rawPart.trim();
      if (!part) continue;
      if (part.includes(">")) {
        const parts = part.split(">").map((s) => s.trim()).filter(Boolean);
        if (parts.length === 2) {
          if (matchesSimple(node, parts[1]) && node.parentElement && matchesSimple(node.parentElement, parts[0])) return true;
          continue;
        }
      }
      if (part.includes(" ")) {
        const tokens = part.split(/\s+/).filter(Boolean);
        if (!matchesSimple(node, tokens[tokens.length - 1])) continue;
        let cur = node.parentElement, ti = tokens.length - 2;
        while (cur && ti >= 0) { if (matchesSimple(cur, tokens[ti])) ti--; cur = cur.parentElement; }
        if (ti < 0) return true;
        continue;
      }
      let ok = true, rest = part;
      const attrs = [];
      rest = rest.replace(/\[([^\]]+)\]/g, (_, inner) => { attrs.push(inner); return ""; });
      const idM = rest.match(/#([a-zA-Z0-9_-]+)/);
      if (idM) { if (node.id !== idM[1]) ok = false; rest = rest.replace(idM[0], ""); }
      const clss = rest.match(/\.[a-zA-Z0-9_-]+/g) || [];
      for (const cm of clss) { if (!node.classList?.contains(cm.slice(1))) ok = false; rest = rest.replace(cm, ""); }
      if (rest && rest !== "*" && node.tagName !== rest.toUpperCase()) ok = false;
      for (const am of attrs) {
        const eq = am.indexOf("=");
        if (eq >= 0) {
          const k = am.slice(0, eq).trim();
          const v = am.slice(eq + 1).trim().replace(/^["']|["']$/g, "");
          if (node.getAttribute(k) !== v) ok = false;
        } else if (!node.hasAttribute(am.trim())) ok = false;
      }
      if (ok) return true;
    }
    return false;
  }
  function walk(root, pred) {
    for (const ch of root.children || []) {
      if (pred(ch)) return ch;
      const hit = walk(ch, pred);
      if (hit) return hit;
    }
    return null;
  }
  function collect(root, pred, out = []) {
    for (const ch of root.children || []) {
      if (pred(ch)) out.push(ch);
      collect(ch, pred, out);
    }
    return out;
  }
  function makeEl(id = "", tagName = "DIV") {
    const listeners = new Map(), attrs = new Map(), styles = new Map();
    const el = {
      id, tagName, nodeType: 1, _className: "", _textOnly: "",
      value: "", hidden: false, disabled: false, checked: false, open: false, inert: false, tabIndex: 0,
      title: "", href: "",
      dataset: {}, children: [], parentElement: null, parentNode: null,
      scrollTop: 0, clientHeight: 760, scrollWidth: 600, clientWidth: 600, offsetWidth: 600,
      _customScrollHeight: null,
      style: {
        transform: "", opacity: "", transition: "", overflowAnchor: "", willChange: "", width: "", height: "",
        setProperty(k, v) { styles.set(k, String(v)); },
        getPropertyValue(k) { return styles.get(k) || ""; },
        removeProperty(k) { styles.delete(k); },
      },
      get childNodes() { return el.children; },
      get offsetHeight() { return 40; },
      get scrollHeight() { return el._customScrollHeight != null ? el._customScrollHeight : Math.max(el.clientHeight, (el.children.length || 1) * 80); },
      get isConnected() { return true; },
      get firstElementChild() { return el.children[0] || null; },
      get firstChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get nextElementSibling() {
        const p = el.parentElement;
        if (!p) return null;
        const idx = p.children.indexOf(el);
        return idx >= 0 ? (p.children[idx + 1] || null) : null;
      },
      get className() { return el._className; },
      set className(v) { el.classList._setFromString(v); },
      get textContent() {
        if (el.children.length) return el.children.map((c) => c.textContent).join("");
        return el._textOnly || "";
      },
      set textContent(v) { el.children = []; el._textOnly = String(v ?? ""); },
      get innerHTML() {
        if (el.children.length) return el.children.map((c) => c.outerHTML).join("");
        return el._textOnly || "";
      },
      set innerHTML(v) { parseHtmlInto(el, v); },
      get outerHTML() {
        const tag = el.tagName.toLowerCase();
        const parts = [];
        if (el.id) parts.push('id="' + escAttr(el.id) + '"');
        if (el._className) parts.push('class="' + escAttr(el._className) + '"');
        for (const [k, v] of attrs.entries()) {
          if (k === "id" || k === "class") continue;
          parts.push(k + '="' + escAttr(v) + '"');
        }
        for (const [dk, dv] of Object.entries(el.dataset)) {
          if (dv === undefined) continue;
          const ak = "data-" + dk.replace(/[A-Z]/g, (m) => "-" + m.toLowerCase());
          if (!attrs.has(ak)) parts.push(ak + '="' + escAttr(dv) + '"');
        }
        return (parts.length ? "<" + tag + " " + parts.join(" ") + ">" : "<" + tag + ">") + el.innerHTML + "</" + tag + ">";
      },
      get content() {
        if (el.tagName === "TEMPLATE") return { children: el.children, childNodes: el.children, get firstElementChild() { return el.children[0] || null; } };
        return el._metaContent || "";
      },
      set content(v) { el._metaContent = String(v ?? ""); },
      appendChild(child) {
        if (!child) return child;
        if (child.tagName === "FRAGMENT") {
          for (const sub of [...child.children]) el.appendChild(sub);
          return child;
        }
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el; child.parentNode = el;
        el.children.push(child);
        return child;
      },
      insertBefore(child, ref) {
        if (!child) return child;
        if (child.tagName === "FRAGMENT") {
          for (const sub of [...child.children]) el.insertBefore(sub, ref);
          return child;
        }
        if (child.parentElement) child.parentElement.removeChild(child);
        child.parentElement = el; child.parentNode = el;
        const idx = ref ? el.children.indexOf(ref) : -1;
        if (idx >= 0) el.children.splice(idx, 0, child);
        else el.children.push(child);
        return child;
      },
      removeChild(child) {
        const idx = el.children.indexOf(child);
        if (idx >= 0) { el.children.splice(idx, 1); child.parentElement = null; child.parentNode = null; }
        return child;
      },
      replaceChild(next, old) {
        const idx = el.children.indexOf(old);
        if (idx < 0) return old;
        if (next.parentElement) next.parentElement.removeChild(next);
        next.parentElement = el; next.parentNode = el;
        el.children[idx] = next;
        old.parentElement = null; old.parentNode = null;
        return old;
      },
      replaceChildren(...ns) {
        for (const c of el.children) { c.parentElement = null; c.parentNode = null; }
        el.children = [];
        for (const n of ns) if (n && typeof n === "object") el.appendChild(n);
      },
      remove() { if (el.parentElement) el.parentElement.removeChild(el); },
      append(...ns) { for (const n of ns) if (n && typeof n === "object") el.appendChild(n); },
      after() {},
      contains(target) { let cur = target; while (cur) { if (cur === el) return true; cur = cur.parentElement; } return false; },
      setAttribute(k, v) {
        const sv = String(v);
        if (k === "id") { el.id = sv; return; }
        if (k === "class") { el.className = sv; return; }
        if (k === "title") { el.title = sv; }
        attrs.set(k, sv);
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          el.dataset[dk] = sv;
        }
      },
      getAttribute(k) {
        if (k === "id") return el.id || null;
        if (k === "class") return el._className || null;
        if (k === "title") return el.title || (attrs.has(k) ? attrs.get(k) : null);
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          if (el.dataset[dk] !== undefined) return String(el.dataset[dk]);
        }
        return attrs.has(k) ? attrs.get(k) : null;
      },
      hasAttribute(k) { return el.getAttribute(k) !== null; },
      removeAttribute(k) {
        attrs.delete(k);
        if (k === "title") el.title = "";
        if (k.startsWith("data-")) {
          const dk = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
          delete el.dataset[dk];
        }
      },
      matches(sel) { return matchesSimple(el, sel); },
      closest(sel) {
        let cur = el;
        while (cur) { if (matchesSimple(cur, sel)) return cur; cur = cur.parentElement; }
        return null;
      },
      querySelector(sel) {
        if (sel.startsWith(":scope >")) {
          const sub = sel.split(",").map((p) => p.trim().replace(/^:scope\s*>\s*/, "")).join(", ");
          return el.children.find((c) => matchesSimple(c, sub)) || null;
        }
        return walk(el, (n) => matchesSimple(n, sel));
      },
      querySelectorAll(sel) {
        if (sel.startsWith(":scope >")) {
          const sub = sel.split(",").map((p) => p.trim().replace(/^:scope\s*>\s*/, "")).join(", ");
          return el.children.filter((c) => matchesSimple(c, sub));
        }
        return collect(el, (n) => matchesSimple(n, sel));
      },
      addEventListener(type, fn) { if (!listeners.has(type)) listeners.set(type, []); listeners.get(type).push(fn); },
      removeEventListener(type, fn) { const arr = listeners.get(type); if (arr) listeners.set(type, arr.filter((f) => f !== fn)); },
      getBoundingClientRect() { return { top: 0, bottom: 60, left: 0, right: 600, width: 600, height: 60 }; },
      focus() {}, blur() {}, scrollIntoView() {}, showModal() { el.open = true; }, close() { el.open = false; },
    };
    el.classList = makeClassList(el);
    Object.defineProperties(el, {
      parentNode: { value: null, writable: true, enumerable: false, configurable: true },
      parentElement: { value: null, writable: true, enumerable: false, configurable: true },
      [Symbol.for("nodejs.util.inspect.custom")]: { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + (el._className ? "." + el._className : "") + ">", enumerable: false, configurable: true },
    });
    return el;
  }

  const els = new Map();
  const getEl = (sel) => {
    if (!els.has(sel)) {
      const id = sel.startsWith("#") ? sel.slice(1) : sel;
      const tag = sel.includes("input") ? "TEXTAREA" : "DIV";
      els.set(sel, makeEl(id, tag));
    }
    return els.get(sel);
  };
  const body = makeEl("body", "BODY");
  const htmlEl = makeEl("html", "HTML");
  htmlEl.appendChild(body);
  const vCalico = getEl("#v-calico");
  const scroller = makeEl("super-scroller", "DIV");
  const superThread = getEl("#super-thread");
  const superWorking = getEl("#super-working");
  superWorking.hidden = true;
  scroller.appendChild(superThread);
  scroller.appendChild(superWorking);
  vCalico.appendChild(scroller);
  const tdDrawer = getEl("#thread-drawer");
  const tdBody = getEl("#td-body");
  const tdList = getEl("#td-list");
  tdBody.appendChild(tdList);
  tdDrawer.appendChild(tdBody);
  const thPopList = getEl("#calico-threads-list");
  body.appendChild(vCalico);
  body.appendChild(tdDrawer);
  body.appendChild(thPopList);
  for (const s of ["#app", "#login", "#super-composer", "#super-input", "#router-kind", "#router-status", "#router-queue", "#router-ctx", "#re-draft", "#crew", "#file-view", "#super-jump", "#td-title", "#td-meta", "#td-locate-root", "#td-input", "#np-threads-cnt"]) {
    const e = getEl(s);
    if (!e.parentElement) body.appendChild(e);
  }
  getEl("#re-draft").appendChild(makeEl("", "BUTTON"));
  getEl("#file-view").hidden = true;
  getEl("#login").hidden = true;
  getEl("#app").hidden = false;

  const ls = new Map([["calico.lang", JSON.stringify("zh")]]);
  const storage = {
    getItem(k) { return ls.has(k) ? ls.get(k) : null; },
    setItem(k, v) { ls.set(k, String(v)); },
    removeItem(k) { ls.delete(k); },
  };
  const document = {
    head: makeEl("head", "HEAD"),
    hidden: false, visibilityState: "visible", documentElement: htmlEl, body,
    title: "Calico", activeElement: null,
    getElementById(id) { return getEl("#" + id); },
    querySelector(sel) {
      if (sel.startsWith("#") && !sel.includes(" ")) return getEl(sel);
      if (sel === "#re-draft button") return getEl("#re-draft").firstElementChild;
      return walk(htmlEl, (n) => matchesSimple(n, sel));
    },
    querySelectorAll(sel) { return collect(htmlEl, (n) => matchesSimple(n, sel)); },
    createElement(tag) { return makeEl("", tag.toUpperCase()); },
    createDocumentFragment() { return makeEl("", "FRAGMENT"); },
    addEventListener(type, fn) { if (type === "click") docClickListeners.push(fn); },
    removeEventListener() {},
  };

  function FakeDate(...args) {
    if (!(this instanceof FakeDate)) return new Date(fakeNow).toString();
    if (args.length === 0) return new Date(fakeNow);
    return new Date(...args);
  }
  FakeDate.now = () => fakeNow;
  FakeDate.parse = Date.parse;
  FakeDate.UTC = Date.UTC;
  FakeDate.prototype = Date.prototype;

  const ctx = {
    window: null, self: null, globalThis: null, document,
    innerWidth: 1280, innerHeight: 800, devicePixelRatio: 1, scrollTo() {},
    navigator: { userAgent: "Mozilla/5.0", language: "zh-CN", languages: ["zh-CN"] },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", pathname: "/", search: "", hostname: "127.0.0.1", reload() {} },
    history: { replaceState() {}, pushState() {} },
    localStorage: storage, sessionStorage: storage,
    Date: FakeDate,
    performance: { now: () => fakeNow },
    CSS: { escape: (s) => String(s), supports: () => true },
    URLSearchParams, URL, AbortController,
    Event: class { constructor(t) { this.type = t; } },
    CustomEvent: function(t, o) { this.type = t; this.detail = o?.detail; },
    HTMLElement: { prototype: {} }, HTMLDialogElement: { prototype: {} },
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    EventSource: Object.assign(function() { this.readyState = 1; this.addEventListener = () => {}; this.close = () => {}; }, { OPEN: 1, CLOSED: 2 }),
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    requestAnimationFrame(fn) { const id = rafSeq++; rafQueue.push({ id, fn }); return id; },
    cancelAnimationFrame(id) { rafQueue = rafQueue.filter((r) => r.id !== id); },
    setTimeout(fn, ms = 0) { const id = timerSeq++; timers.set(id, { fn, at: fakeNow + Math.max(0, Number(ms) || 0), interval: null }); return id; },
    clearTimeout(id) { timers.delete(id); },
    setInterval(fn, ms = 1000) { const id = timerSeq++; const step = Math.max(1, Number(ms) || 1000); timers.set(id, { fn, at: fakeNow + step, interval: step }); return id; },
    clearInterval(id) { timers.delete(id); },
    fetch: async (url, init = {}) => {
      let body = null;
      try { body = init.body ? JSON.parse(init.body) : null; } catch {}
      apiCalls.push({ url, method: init.method || (init.body ? "POST" : "GET"), body });
      const mkResp = (obj) => {
        const raw = JSON.stringify(obj);
        return {
          ok: true,
          status: 200,
          headers: { get: (k) => (String(k || "").toLowerCase() === "content-type" ? "application/json" : null) },
          json: async () => obj,
          text: async () => raw,
        };
      };
      if (url === "/api/super/settings" && (!init.method || init.method === "GET") && !init.body) {
        return mkResp({ settings: { paused: true } });
      }
      if (url === "/api/super/settings") {
        return mkResp({ ok: true, settings: body?.settings || { paused: false } });
      }
      if (url === "/api/super/resend") {
        return mkResp({ ok: true, entry_id: body?.entry_id || "", trigger: "t901", state: "queued", already_active: false });
      }
      if (url === "/api/super/ask-reply") {
        return mkResp({ ok: true, entry_id: body?.entry_id || "", trigger: "t902", state: "queued", already_active: false });
      }
      return mkResp({ ok: true });
    },
    confirm: () => true,
    console,
  };
  ctx.window = ctx; ctx.self = ctx; ctx.globalThis = ctx;
  ctx.window.addEventListener = () => {};
  ctx.window.removeEventListener = () => {};
  ctx.window.dispatchEvent = () => {};

  vm.createContext(ctx);
  vm.runInContext(i18nSrc, ctx, { filename: "web/i18n.js" });
  vm.runInContext(cacheSrc, ctx, { filename: "web/cache.js" });
  const marker = "  boot();\n})();";
  const expose = "  globalThis.__T = { setView: (v) => { view = v; }, setActiveThread: (r) => { activeThreadRoot = r; }, openThreadDrawer: (...a) => openThreadDrawer(...a), closeThreadDrawer: (...a) => closeThreadDrawer(...a), applyLiveSuper: (s, o) => applyLiveSuper(s, o), renderSuper: (o) => renderSuper(o), renderCalicoThreadsMenu: (i, e) => renderCalicoThreadsMenu(i, e), noteCalicoUserScroll: (sc) => noteCalicoUserScroll(sc, { checkedProg: true }), getSup: () => sup };\n})();";
  assert.ok(appSrc.includes(marker), "failed to locate final boot() marker");
  topicFixture.install(ctx);
  vm.runInContext(topicFixture.instrument(appSrc.replace(marker, expose)), ctx, { filename: "app.js" });

  function flushRAF() {
    let guard = 0;
    while (rafQueue.length && guard++ < 20) {
      const q = rafQueue; rafQueue = [];
      for (const r of q) r.fn(fakeNow);
    }
  }
  function advance(ms) {
    const target = fakeNow + ms;
    while (true) {
      let nextId = null, nextAt = target + 1;
      for (const [id, t] of timers.entries()) {
        if (t.at <= target && t.at < nextAt) { nextAt = t.at; nextId = id; }
      }
      if (nextId === null) break;
      const t = timers.get(nextId);
      fakeNow = t.at;
      if (t.interval) t.at += t.interval; else timers.delete(nextId);
      t.fn();
      flushRAF();
    }
    fakeNow = target;
    flushRAF();
  }
  function clickEl(target) {
    const ev = { target, preventDefault() {}, stopPropagation() {} };
    for (const fn of docClickListeners) fn(ev);
  }
  async function flushMicrotasks() {
    for (let i = 0; i < 4; i++) {
      await new Promise((r) => setImmediate(r));
      flushRAF();
    }
  }
  const isoNow = () => new Date(fakeNow).toISOString();
  return { ctx, T: ctx.__T, getEl, scroller, apiCalls, advance, flushRAF, flushMicrotasks, clickEl, isoNow };
}

(async () => {
// ─── 1. Queued plain user message shows left static pure-SVG paw immediately (zero vertical bar) ───
{
  const E = createEnv();
  E.T.setView("calico");
  const box = E.getEl("#super-thread");
  const e1 = { id: "e1", role: "user", text: "普通排队测试", at: E.isoNow() };

  // Seed live session first (so next update represents a live send during session).
  E.T.applyLiveSuper({ router: { alive: true, status: "idle" }, entries: [], workers: [], pending: [], pinned: [] });
  E.flushRAF();

  E.T.applyLiveSuper({
    router: { alive: true, status: "idle", queued_chat: true },
    entries: [e1],
    msg_states: { e1: { state: "queued", since: E.isoNow() } },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  const mine0 = box.querySelector(".mine");
  const row0 = mine0.querySelector(".mine-bubble-row");
  const bubble0 = row0.querySelector(".msg.user");
  const slot = row0.querySelector(".silent-ack-slot.is-corner-paw[data-msg-state='queued']");
  assert.ok(slot, "plain queued message immediately shows bottom-right static paw on user bubble");
  assert.equal(row0.children[0], bubble0, ".msg.user sits first inside .mine-bubble-row");
  assert.equal(row0.children[1], slot, "corner paw sits after .msg.user inside .mine-bubble-row");
  assert.equal(slot.querySelector(".ms-txt"), null, "plain queued corner paw has no noisy text label");
  assert.equal(mine0.querySelector(".mine-state-bar"), null, "plain queued adds zero vertical bar below bubble");
  assert.equal(slot.querySelector(".msg-state").getAttribute("title"), "排队中", "queued paw keeps ZH hover tooltip 排队中");
  assert.ok(slot.querySelector("svg.ms-paw") && !slot.querySelector("svg.ms-paw.is-breathing"), "queued paw is static monochrome SVG (not breathing)");
  assert.equal(slot.querySelector(".ms-dot"), null, "queued state uses paw SVG instead of generic dot");

  E.advance(2100);
  assert.equal(box.querySelector(".mine"), mine0, ".mine preserved in-place over time");
  assert.equal(mine0.querySelector(".msg.user"), bubble0, ".msg.user preserved in-place");
  assert.equal(mine0.querySelector(".mine-state-bar"), null, "still zero vertical bar below bubble after 2s");
}

// ─── 2. Queued blockers: paused shows left paw + below-bubble 1-click resume; rotating/auth keep left paw tooltip only ───
{
  const E = createEnv();
  E.T.setView("calico");
  const box = E.getEl("#super-thread");
  const e1 = { id: "e1", role: "user", text: "阻滞态测试", at: E.isoNow() };
  E.T.applyLiveSuper({ router: { alive: true, status: "idle" }, entries: [], workers: [], pending: [], pinned: [] });
  E.flushRAF();

  E.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    paused: true,
    entries: [e1],
    msg_states: { e1: { state: "queued", reason: "paused", since: E.isoNow() } },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  assert.ok(box.querySelector(".mine .mine-bubble-row .silent-ack-slot.is-corner-paw[data-msg-reason='paused'] svg.ms-paw"), "paused queued state keeps bottom-right static paw");
  const pausedBar = box.querySelector(".mine .mine-state-bar[data-msg-reason='paused']");
  assert.ok(pausedBar, "paused queued state adds clickable action bar below bubble");
  assert.equal(pausedBar.querySelector(".ms-txt").textContent, "已暂停");
  const resumeBtn = pausedBar.querySelector("button[data-msg-resume]");
  assert.ok(resumeBtn && resumeBtn.textContent === "恢复投递", "paused state offers 1-click 恢复投递");

  // Click 恢复投递 -> POST /api/super/settings with paused=false
  E.clickEl(resumeBtn);
  await E.flushMicrotasks();
  const saveCall = E.apiCalls.find((c) => c.url === "/api/super/settings" && c.method === "POST");
  assert.ok(saveCall && saveCall.body?.settings?.paused === false, "clicking 恢复投递 unpauses delivery in one step");

  // Rotating & auth blockers keep left static paw with tooltip and zero below-bubble bar
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle", handover: true },
    entries: [e1],
    msg_states: { e1: { state: "queued", reason: "rotating", since: E.isoNow() } },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  assert.equal(box.querySelector(".mine .mine-bubble-row .silent-ack-slot[data-msg-reason='rotating'] .msg-state").getAttribute("title"), "交接后处理", "rotating exposes 交接后处理 on left paw tooltip");
  assert.equal(box.querySelector(".mine .mine-state-bar"), null, "rotating adds zero vertical bar below bubble");

  E.T.applyLiveSuper({
    router: { alive: false, status: "asleep" },
    entries: [e1],
    msg_states: { e1: { state: "queued", reason: "auth", since: E.isoNow() } },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  assert.equal(box.querySelector(".mine .mine-bubble-row .silent-ack-slot[data-msg-reason='auth'] .msg-state").getAttribute("title"), "待登录", "auth exposes 待登录 on left paw tooltip");
  assert.equal(box.querySelector(".mine .mine-state-bar"), null, "auth adds zero vertical bar below bubble");
}

// ─── 3. Processing: uniformly shown as left breathing paw at bottom & scrolled up; retrying updates hover tooltip only ───
{
  const E = createEnv();
  E.T.setView("calico");
  const box = E.getEl("#super-thread");
  const e1 = { id: "e1", role: "user", text: "处理中单条测试", at: E.isoNow() };
  E.T.applyLiveSuper({
    router: { alive: true, status: "working", turn_kind: "chat" },
    entries: [e1],
    msg_states: { e1: { state: "processing", since: E.isoNow() } },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  const procSlot0 = box.querySelector(".mine .mine-bubble-row .silent-ack-slot.is-corner-paw[data-msg-state='processing']");
  assert.ok(procSlot0, "single main-chat processing shows bottom-right breathing paw uniformly at bottom");
  const pawSvg0 = procSlot0.querySelector("svg.ms-paw.is-breathing");
  assert.ok(pawSvg0, "processing left paw breathes");
  assert.equal(procSlot0.querySelector(".ms-dot"), null, "processing uses paw SVG instead of generic dot");
  assert.equal(procSlot0.querySelector(".ms-txt"), null, "normal processing renders paw-only without noisy text");
  assert.equal(box.querySelector(".mine .mine-state-bar"), null, "processing adds zero below-bubble bar");

  // Scroll up away from bottom -> exact same left paw DOM node stays untouched (zero jump/toggle)
  E.scroller._customScrollHeight = 2000;
  E.scroller.scrollTop = 100;
  E.T.noteCalicoUserScroll(E.scroller);
  E.advance(200);
  assert.equal(box.querySelector(".mine .mine-bubble-row .silent-ack-slot"), procSlot0, "scrolling up preserves exact same processing paw node");
  assert.equal(box.querySelector(".mine .mine-bubble-row svg.ms-paw.is-breathing"), pawSvg0, "scrolling up keeps breathing SVG untouched");

  // Retrying state updates hover title/aria-label in-place without adding below-bubble text
  E.T.applyLiveSuper({
    router: { alive: true, status: "working", turn_kind: "chat", activity: "retrying" },
    entries: [e1],
    msg_states: { e1: { state: "processing", reason: "retrying", since: E.isoNow() } },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  assert.equal(box.querySelector(".mine .mine-bubble-row svg.ms-paw.is-breathing"), pawSvg0, "retrying preserves breathing paw SVG in-place");
  assert.equal(box.querySelector(".mine .mine-bubble-row .msg-state.is-retrying").getAttribute("title"), "Calico 正在重试", "retrying shows hover tooltip Calico 正在重试");
  assert.equal(box.querySelector(".mine .mine-bubble-row .ms-txt"), null, "retrying keeps pure left paw without text expansion");
  assert.equal(box.querySelector(".mine .mine-state-bar"), null, "retrying adds zero below-bubble bar");

  // Scroll back to bottom + normal processing -> left paw stays continuous without disappearing
  E.scroller.scrollTop = 1240;
  E.T.noteCalicoUserScroll(E.scroller);
  E.T.applyLiveSuper({
    router: { alive: true, status: "working", turn_kind: "chat" },
    entries: [e1],
    msg_states: { e1: { state: "processing", since: E.isoNow() } },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  assert.equal(box.querySelector(".mine .mine-bubble-row svg.ms-paw.is-breathing"), pawSvg0, "returning to bottom keeps processing paw continuous");
}

// ─── 4. Consecutive burst: zero collapsing / zero single-vs-burst vertical jump; missed stays below bubble ───
{
  const E = createEnv();
  E.T.setView("calico");
  const box = E.getEl("#super-thread");
  const u1 = { id: "e1", role: "user", text: "第一条", at: E.isoNow() };
  const u2 = { id: "e2", role: "user", text: "第二条", at: E.isoNow() };
  const u3 = { id: "e3", role: "user", text: "第三条", at: E.isoNow() };

  // 3 consecutive queued -> every queued bubble keeps its own quiet left static paw (zero collapsing, zero below bar)
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle", queued_chat: true },
    entries: [u1, u2, u3],
    msg_states: {
      e1: { state: "queued", since: E.isoNow() },
      e2: { state: "queued", since: E.isoNow() },
      e3: { state: "queued", since: E.isoNow() },
    },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  const mines1 = box.querySelectorAll(".mine");
  assert.equal(mines1.length, 3);
  for (let i = 0; i < 3; i++) {
    const paw = mines1[i].querySelector(".mine-bubble-row .silent-ack-slot.is-corner-paw[data-msg-state='queued'] svg.ms-paw");
    assert.ok(paw && !paw.classList.contains("is-breathing"), "burst queued u" + (i + 1) + " keeps quiet corner static paw");
    assert.equal(mines1[i].querySelector(".mine-state-bar"), null, "burst queued u" + (i + 1) + " has zero below-bubble bar");
  }

  // u1 processing + [u2, u3] queued -> u1 breathing corner paw, u2/u3 static corner paw, zero vertical bounce
  E.T.applyLiveSuper({
    router: { alive: true, status: "working", turn_kind: "chat", queued_chat: true },
    entries: [u1, u2, u3],
    msg_states: {
      e1: { state: "processing", since: E.isoNow() },
      e2: { state: "queued", since: E.isoNow() },
      e3: { state: "queued", since: E.isoNow() },
    },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  const mines2 = box.querySelectorAll(".mine");
  assert.ok(mines2[0].querySelector(".mine-bubble-row .silent-ack-slot.is-corner-paw svg.ms-paw.is-breathing"), "u1 processing shows corner breathing paw");
  assert.ok(mines2[1].querySelector(".mine-bubble-row .silent-ack-slot.is-corner-paw[data-msg-state='queued'] svg.ms-paw") && !mines2[1].querySelector("svg.ms-paw.is-breathing"), "u2 queued keeps corner static paw");
  assert.ok(mines2[2].querySelector(".mine-bubble-row .silent-ack-slot.is-corner-paw[data-msg-state='queued'] svg.ms-paw") && !mines2[2].querySelector("svg.ms-paw.is-breathing"), "u3 queued keeps corner static paw");
  assert.equal(box.querySelector(".mine-state-bar"), null, "processing+queued burst adds zero below-bubble bars");

  // [u1, u2] consecutive processing -> BOTH show corner breathing paw uniformly (no collapsing jump)
  E.T.applyLiveSuper({
    router: { alive: true, status: "working", turn_kind: "chat" },
    entries: [u1, u2],
    msg_states: {
      e1: { state: "processing", since: E.isoNow() },
      e2: { state: "processing", since: E.isoNow() },
    },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  const mines3 = box.querySelectorAll(".mine");
  assert.ok(mines3[0].querySelector(".mine-bubble-row .silent-ack-slot.is-corner-paw svg.ms-paw.is-breathing"), "consecutive processing u1 shows corner breathing paw");
  assert.ok(mines3[1].querySelector(".mine-bubble-row .silent-ack-slot.is-corner-paw svg.ms-paw.is-breathing"), "consecutive processing u2 shows corner breathing paw");

  // [u1, u2] missed -> NEVER collapses, both show orange below-bubble 未处理 · 重送 with zero left paw
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    entries: [u1, u2],
    msg_states: {
      e1: { state: "missed", reason: "interrupted", since: E.isoNow() },
      e2: { state: "missed", reason: "error", since: E.isoNow(), switch: true },
    },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  const mines4 = box.querySelectorAll(".mine");
  assert.ok(mines4[0].querySelector(".mine-state-bar button[data-msg-resend='e1']"), "missed u1 shows below-bubble resend");
  assert.ok(mines4[1].querySelector(".mine-state-bar button[data-msg-resend='e2']"), "missed u2 shows below-bubble resend");
  assert.equal(mines4[0].querySelector(".mine-state-bar button[data-act='open-engine-pop']"), null, "unblocked missed u1 offers no engine switch");
  assert.ok(mines4[1].querySelector(".mine-state-bar button[data-act='open-engine-pop']"), "blocked missed u2 offers engine switch");
  assert.equal(mines4[0].querySelector(".mine-bubble-row .silent-ack-slot"), null, "missed u1 has no left paw");
  assert.equal(mines4[1].querySelector(".mine-bubble-row .silent-ack-slot"), null, "missed u2 has no left paw");
}

// ─── 5. Missed -> 1-click in-place resend (zero duplicate bubbles) ───
{
  const E = createEnv();
  E.T.setView("calico");
  const box = E.getEl("#super-thread");
  const u1 = { id: "e1", role: "user", text: "刚才断了重送这条", at: E.isoNow() };
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    entries: [u1],
    msg_states: { e1: { state: "missed", reason: "error", since: E.isoNow() } },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  const resendBtn = box.querySelector("button[data-msg-resend='e1']");
  assert.ok(resendBtn && resendBtn.textContent === "重送");
  assert.equal(box.querySelector(".msg-state.is-missed .ms-txt").textContent, "未处理");

  E.clickEl(resendBtn);
  await E.flushMicrotasks();
  const call = E.apiCalls.find((c) => c.url === "/api/super/resend");
  assert.ok(call && call.body?.entry_id === "e1", "clicking 重送 calls POST /api/super/resend");
  assert.equal(box.querySelectorAll(".mine").length, 1, "resend creates zero duplicate bubbles");
  assert.equal(box.querySelector(".msg-state.is-missed"), null, "missed indicator cleared optimistically after resend");
}

// ─── 6. Silent ack synced into in-place topic stage + 让它回一句 + active states + EN i18n ───
{
  const E = createEnv();
  E.T.setView("calico");
  const thPopList = E.getEl("#calico-threads-list");
  const box = E.getEl("#super-thread");

  const r1 = { id: "e1", role: "user", text: "记下这条规范", topic: "规范整理", silent_ack: true, at: E.isoNow() };
  const r2 = { id: "e2", role: "calico", text: "好的，还有其他补充吗？", topic: "规范整理", re: { entry: "e1", who: "你", text: r1.text }, at: E.isoNow() };
  const r3 = { id: "e3", role: "user", text: "再补一条排查步骤", topic: "规范整理", re: { entry: "e2", who: "Calico", text: r2.text }, at: E.isoNow() };
  const solo = { id: "e9", role: "user", text: "顺口打个招呼", at: E.isoNow() };

  E.T.applyLiveSuper({
    router: { alive: true, status: "working", turn_kind: "chat" },
    entries: [r1, r2, r3, solo],
    msg_states: {
      e3: { state: "processing", since: E.isoNow() },
      e9: { state: "processing", since: E.isoNow() },
    },
    topics: [
      { root_id: "e1", latest_id: "e3", latest_role: "user", latest_at: E.isoNow(), topic: "规范整理", title: "规范整理", total_count: 3, reply_count: 2, router_busy: true },
      { root_id: "e500", latest_id: "e505", latest_role: "user", latest_at: E.isoNow(), topic: "远古活跃话题", title: "远古活跃话题", total_count: 5, reply_count: 4, router_busy: true },
    ],
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();

  // Enter in-place topic filter for e1 -> verify silent_ack paw + 让它回一句 AND processing dot on e3 inside filtered stage!
  E.T.openThreadDrawer("e1", "", "", { immediate: true });
  E.flushRAF();
  const topicNodes = box.querySelectorAll(".mine, .say");
  assert.equal(topicNodes.length, 3, "topic filter renders all 3 messages in topic");
  const topicAckSlot = topicNodes[0].querySelector(".silent-ack-slot.has-ask-reply");
  assert.ok(topicAckSlot, "silent_ack paw synced into in-place topic stage");
  const topicAckBtn = topicAckSlot.querySelector("button.silent-ack");
  const topicAskBtn = topicAckSlot.querySelector("button[data-msg-ask-reply='e1']");
  assert.ok(topicAckBtn && topicAskBtn && topicAskBtn.textContent === "让它回一句", "让它回一句 attached inside silent-ack slot");
  assert.equal(topicAskBtn.getAttribute("tabindex"), "-1", "让它回一句 non-focusable at rest");
  E.clickEl(topicAckBtn);
  assert.equal(topicAckSlot.classList.contains("is-revealed"), true, "tap on paw reveals slot");
  assert.equal(topicAskBtn.getAttribute("tabindex"), "0", "tap on paw makes 让它回一句 focusable");

  // e3 inside topic filter shows processing breathing paw immediately
  assert.ok(topicNodes[2].querySelector(".silent-ack-slot[data-msg-state='processing'] svg.ms-paw.is-breathing"), "topic-filtered user message shows breathing paw while processing");

  // Notebook/Topics list shows soft breathing dot for BOTH in-window and off-window busy topics, NOT solo non-topic message
  const topicRows = thPopList.querySelectorAll(".th-row-wrap");
  const pickIdOf = (n) => n.querySelector(".th-pop-item")?.getAttribute("data-th-pick") || "";
  const inWinRow = topicRows.find((n) => pickIdOf(n) === "e1");
  const offWinRow = topicRows.find((n) => pickIdOf(n) === "e500");
  const soloRow = topicRows.find((n) => pickIdOf(n) === "e9");
  assert.ok(inWinRow && inWinRow.querySelector(".th-pop-dot.is-calico-busy"), "in-window active topic gets soft breathing dot");
  assert.ok(offWinRow && offWinRow.querySelector(".th-pop-dot.is-calico-busy"), "off-window router_busy topic gets soft breathing dot");
  assert.equal(soloRow, undefined, "casual standalone 1-message chat does not spawn spurious topic row");

  // EN i18n check before clicking ask-reply
  E.ctx.CalicoI18n.setLang("en");
  E.T.renderSuper({ force: true });
  assert.equal(box.querySelector("button[data-msg-ask-reply='e1']").textContent, "Ask for reply", "EN ask-reply label");
  E.ctx.CalicoI18n.setLang("zh");
  E.T.renderSuper({ force: true });

  // Click 让它回一句 -> POST /api/super/ask-reply, clears paw, zero duplicate bubbles
  E.clickEl(box.querySelector("button[data-msg-ask-reply='e1']"));
  await E.flushMicrotasks();
  const askCall = E.apiCalls.find((c) => c.url === "/api/super/ask-reply");
  assert.ok(askCall && askCall.body?.entry_id === "e1", "clicking 让它回一句 calls POST /api/super/ask-reply");
  E.T.closeThreadDrawer({ immediate: true });
  E.flushRAF();
  assert.equal(box.querySelectorAll(".mine").length, 3, "ask-reply creates zero duplicate bubbles in main chat");

  // Replied messages have 100% zero indicators & topic breathing dot clears
  const r4 = { id: "e4", role: "calico", text: "已补充完成。", topic: "规范整理", re: { entry: "e3", who: "你", text: r3.text }, at: E.isoNow() };
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    entries: [{ ...r1, silent_ack: false }, r2, r3, r4],
    msg_states: {},
    topics: [
      { root_id: "e1", latest_id: "e4", latest_role: "calico", latest_at: E.isoNow(), topic: "规范整理", title: "规范整理", total_count: 4, reply_count: 3, router_busy: false },
    ],
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  assert.equal(box.querySelector(".silent-ack-slot"), null, "replied messages have 100% zero indicators");
  assert.equal(thPopList.querySelector(".th-pop-dot.is-calico-busy"), null, "topic breathing dot clears once Calico replies");
}

// ─── 7. Frameless inline decision receipt CSS & unified Calico paw motion contract ───
{
  const rrSummaryIdx = cssSrc.indexOf(".reply-receipt > summary {");
  assert.ok(rrSummaryIdx >= 0, "CSS must define .reply-receipt > summary");
  const rrSummaryBlock = cssSrc.slice(rrSummaryIdx, cssSrc.indexOf("}", rrSummaryIdx) + 1);
  assert.ok(rrSummaryBlock.includes("border: 0;") && rrSummaryBlock.includes("background: transparent;"), "settled decision receipt summary must be frameless and transparent (no pill border competing with file cards)");
  assert.ok(!rrSummaryBlock.includes("border-radius: 999px"), "settled decision receipt summary must not use capsule 999px pill border");
  assert.ok(cssSrc.includes(".reply-receipt > summary::after {"), "settled decision receipt must place subtle disclosure triangle on trailing ::after");
  assert.ok(!cssSrc.includes(".reply-receipt > summary::before {\n  content: \"\"; width: 11px;"), "old heavy leading ::before chevron must be removed");

  const ipIdx = cssSrc.indexOf(".inplace-receipt {");
  assert.ok(ipIdx >= 0, "CSS must define .inplace-receipt");
  const ipBlock = cssSrc.slice(ipIdx, cssSrc.indexOf("}", ipIdx) + 1);
  assert.ok(ipBlock.includes("border: 0;") && ipBlock.includes("background: transparent;"), "in-place receipt must also be frameless and transparent");

  const wrapIdx = cssSrc.indexOf(".reply-receipt-wrap {");
  assert.ok(wrapIdx >= 0, "CSS must define .reply-receipt-wrap");
  const wrapBlock = cssSrc.slice(wrapIdx, cssSrc.indexOf("}", wrapIdx) + 1);
  assert.ok(wrapBlock.includes("display: flex;") && wrapBlock.includes("align-items: center;") && wrapBlock.includes("justify-content: flex-start;"), "reply-receipt-wrap must anchor micro-state inline beside the receipt");
  assert.ok(!wrapBlock.includes("flex-direction: column") && !wrapBlock.includes("align-items: flex-end"), "reply-receipt-wrap must NOT stack right-aligned column below receipt (eliminates centered floating indicator)");
  assert.ok(cssSrc.includes(".reply-receipt-wrap > .reply-receipt[open] {\n  flex: 1 0 100%;"), "opening details expands cleanly to full row while keeping micro-state left-aligned below");

  assert.ok(!cssSrc.includes(".msg-state .ms-dot"), "generic .ms-dot CSS must be replaced by unified .ms-paw");
  assert.ok(cssSrc.includes(".msg-state .ms-paw {") && cssSrc.includes("@keyframes ms-paw-breathe {"), "CSS must style unified monochrome .ms-paw with breathing keyframes");
  const breatheKfIdx = cssSrc.indexOf("@keyframes ms-paw-breathe {");
  const breatheKfBlock = cssSrc.slice(breatheKfIdx, cssSrc.indexOf("\n}\n", breatheKfIdx) + 2);
  assert.ok(/@keyframes ms-paw-breathe\s*\{[\s\S]*?opacity:\s*\.22;[\s\S]*?opacity:\s*\.62;[\s\S]*?\}/.test(breatheKfBlock), "ms-paw-breathe must smoothly breathe pure opacity (0.22 <-> 0.62)");
  assert.ok(!breatheKfBlock.includes("transform"), "ms-paw-breathe must not apply transform/scale bounce");
  assert.ok(/@keyframes ms-paw-breathe-reduced\s*\{[\s\S]*?opacity:[\s\S]*?\}/.test(cssSrc), "reduced-motion paw animation must use gentle opacity-only fade");
  const reducedKfIdx = cssSrc.indexOf("@keyframes ms-paw-breathe-reduced {");
  const reducedKfBlock = cssSrc.slice(reducedKfIdx, cssSrc.indexOf("}\n", reducedKfIdx + 10) + 1);
  assert.ok(!reducedKfBlock.includes("transform"), "reduced-motion paw fade must not apply transform/scale jitter");
  assert.ok(/@media \(prefers-reduced-motion: reduce\)[\s\S]*?\.msg-state \.ms-paw\.is-breathing\s*\{\s*animation:\s*ms-paw-breathe-reduced/.test(cssSrc), "prefers-reduced-motion: reduce must switch breathing paw to gentle opacity-only transition");
  assert.ok(cssSrc.includes("html.is-bg .msg-state .ms-paw.is-breathing") && cssSrc.includes("html.is-idle .msg-state .ms-paw.is-breathing"), "background/idle tabs must pause paw breathing animation");
  assert.ok(cssSrc.indexOf("@media (pointer: coarse) {\n  .reply-receipt > summary,") > rrSummaryIdx, "coarse pointer hit-area rule must cascade after base .reply-receipt > summary");
  assert.ok(cssSrc.indexOf("@media (forced-colors: active) {\n  .reply-receipt > summary,") > rrSummaryIdx, "forced-colors receipt rule must cascade after base .reply-receipt > summary");
}

// ─── 8. Decision receipt self-contained green checkmark states (ZERO paw stacked on .reply-receipt / .inplace-receipt) ───
{
  const E = createEnv();
  E.T.setView("calico");
  const box = E.getEl("#super-thread");

  const decEntry = {
    id: "d1",
    role: "calico",
    text: "这份报告按当前节奏继续推进吗？",
    options: ["继续推进", "先暂停"],
    pick: { state: "custom", text: "你来判断跟进", in_place: true, at: E.isoNow() },
    at: E.isoNow(),
  };
  const laterMsg = {
    id: "m2",
    role: "calico",
    text: "另一条进展同步。",
    at: E.isoNow(),
  };

  // 8a) Processing decision receipt expresses state via its own bare left green paw (is-processing), ZERO stacked corner paw & ZERO wrapper
  E.T.applyLiveSuper({
    router: { alive: true, status: "working", turn_kind: "chat" },
    entries: [decEntry],
    msg_states: { d1: { state: "processing", since: E.isoNow() } },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  assert.equal(box.querySelector(".reply-receipt-wrap"), null, "processing decision receipt stays bare without wrapper");
  assert.equal(box.querySelector("svg.ms-paw"), null, "decision receipt must NEVER stack a separate ms-paw SVG");
  const procRec0 = box.querySelector("details.reply-receipt.is-processing[data-msg-state='processing']");
  assert.ok(procRec0 && procRec0.querySelector(".rr-ico") && procRec0.querySelectorAll(".rr-ico ellipse").length === 4 && procRec0.querySelector(".rr-ico path"), "processing decision receipt marks itself is-processing to breathe its own bare left green paw");

  // 8b) Non-last processing decision receipt also stays bare with exact same DOM node preserved in-place across polls
  E.T.applyLiveSuper({
    router: { alive: true, status: "working", turn_kind: "chat" },
    entries: [decEntry, laterMsg],
    msg_states: { d1: { state: "processing", since: E.isoNow() } },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  const recNode1 = box.querySelector("details.reply-receipt[data-entry='d1']");
  assert.ok(recNode1 && recNode1.classList.contains("is-processing"), "non-last processing decision receipt breathes its own bare left green paw");
  assert.equal(box.querySelector(".reply-receipt-wrap"), null, "no wrapper or paw added beside processing decision receipt");
  assert.equal(box.querySelector("svg.ms-paw"), null, "no paw SVG stacked beside decision receipt");

  E.T.applyLiveSuper({
    router: { alive: true, status: "working", turn_kind: "chat" },
    entries: [decEntry, laterMsg],
    msg_states: { d1: { state: "processing", since: E.isoNow() } },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  assert.equal(box.querySelector("details.reply-receipt[data-entry='d1']"), recNode1, "repeated poll keeps exact same details.reply-receipt node in-place");

  // 8c) Retrying on decision receipt -> updates classes/tooltip in-place on the same receipt node, ZERO paw
  E.T.applyLiveSuper({
    router: { alive: true, status: "working", turn_kind: "chat", activity: "retrying" },
    entries: [decEntry, laterMsg],
    msg_states: { d1: { state: "processing", reason: "retrying", since: E.isoNow() } },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  assert.equal(box.querySelector("details.reply-receipt[data-entry='d1']"), recNode1, "retrying preserves exact receipt node in-place");
  assert.ok(recNode1.classList.contains("is-processing") && recNode1.classList.contains("is-retrying"), "retrying marks is-processing + is-retrying on receipt");
  assert.equal(recNode1.querySelector("summary").getAttribute("title"), "Calico 正在重试", "retrying exposes tooltip on receipt summary");
  assert.equal(box.querySelector("svg.ms-paw"), null, "retrying decision receipt renders zero paw");

  // 8d) Queued (paused) on decision receipt -> text-only 已暂停 · 恢复投递 with ZERO paw
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    paused: true,
    entries: [decEntry, laterMsg],
    msg_states: { d1: { state: "queued", reason: "paused", since: E.isoNow() } },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  const qSlot = box.querySelector(".reply-receipt-wrap .silent-ack-slot[data-msg-state='queued']");
  assert.ok(qSlot, "paused decision receipt offers inline recovery action");
  assert.equal(qSlot.querySelector("svg.ms-paw"), null, "paused decision receipt renders zero paw SVG");
  assert.equal(qSlot.querySelector(".ms-txt").textContent, "已暂停", "paused decision receipt shows 已暂停");
  assert.equal(qSlot.querySelector("button[data-msg-resume]").textContent, "恢复投递", "paused decision receipt offers 恢复投递");

  // 8e) Missed on decision receipt -> frameless warm amber 未处理 · 重送 with zero paw
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    entries: [decEntry, laterMsg],
    msg_states: { d1: { state: "missed", reason: "interrupted", since: E.isoNow() } },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  const mSlot = box.querySelector(".reply-receipt-wrap .silent-ack-slot[data-msg-state='missed']");
  assert.ok(mSlot && mSlot.querySelector(".msg-state.is-missed .ms-txt").textContent === "未处理", "missed decision receipt shows 未处理");
  assert.equal(mSlot.querySelector("svg.ms-paw"), null, "missed state remains text-only without paw");
  assert.ok(mSlot.querySelector("button[data-msg-resend='d1']"), "missed decision receipt offers 1-click 重送");

  // 8f) Silent ack on decision receipt -> bare static green-paw receipt with ZERO stacked ack-paw
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    entries: [{ ...decEntry, silent_ack: true }, laterMsg],
    msg_states: {},
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  assert.equal(box.querySelector(".reply-receipt-wrap"), null, "silent_ack decision receipt stays bare without wrapper");
  assert.equal(box.querySelector("svg.ack-paw"), null, "silent_ack decision receipt stacks zero ack-paw");
  const ackRec = box.querySelector("details.reply-receipt[data-entry='d1']");
  assert.ok(ackRec && !ackRec.classList.contains("is-processing") && ackRec.querySelector(".rr-ico"), "silent_ack decision receipt settles to calm static bare green paw");

  // 8g) Replied -> bare calm static green-paw receipt, zero indicators
  E.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    entries: [{ ...decEntry, silent_ack: false }, laterMsg],
    msg_states: {},
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  assert.equal(box.querySelector(".reply-receipt-wrap"), null, "replied decision receipt stays bare");
  assert.equal(box.querySelector(".silent-ack-slot"), null, "replied decision receipt has zero micro-state indicators");
  const doneRec = box.querySelector("details.reply-receipt[data-entry='d1']");
  assert.ok(doneRec && !doneRec.classList.contains("is-processing") && !doneRec.classList.contains("is-queued"), "replied decision receipt returns to calm static bare green paw");

  // 8h) In-place receipt (.inplace-receipt) also breathes its own bare left green paw while processing and settles in-place without stacking a separate paw
  const plainMsg = { id: "c10", role: "calico", text: "这是一条普通汇报。", at: E.isoNow() };
  const ipUser = { id: "u10", role: "user", text: "顺手补充一句备注", in_place: true, re: { entry: "c10", who: "Calico", text: plainMsg.text }, at: E.isoNow() };
  // A separating row keeps u10 a non-adjacent in-place reply (adjacent ones read as plain bubbles).
  const sepMsg = { id: "c10s", role: "calico", text: "中间插一条进度。", at: E.isoNow() };
  E.T.applyLiveSuper({
    router: { alive: true, status: "working", turn_kind: "chat" },
    entries: [plainMsg, sepMsg, ipUser],
    msg_states: { u10: { state: "processing", since: E.isoNow() } },
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  const ipBtn1 = box.querySelector("button.inplace-receipt[data-focus-msg='u10']");
  assert.ok(ipBtn1 && ipBtn1.classList.contains("is-processing") && ipBtn1.querySelector(".rr-ico") && ipBtn1.querySelectorAll(".rr-ico ellipse").length === 4 && ipBtn1.querySelector(".rr-ico path"), "processing .inplace-receipt marks is-processing to breathe its own bare green paw");
  assert.equal(box.querySelector(".msg.assistant svg.ms-paw"), null, "in-place receipt stacks zero ms-paw");

  E.T.applyLiveSuper({
    router: { alive: true, status: "idle" },
    entries: [plainMsg, sepMsg, ipUser],
    msg_states: {},
    workers: [], pending: [], pinned: [],
  });
  E.flushRAF();
  const ipBtn2 = box.querySelector("button.inplace-receipt[data-focus-msg='u10']");
  assert.equal(ipBtn2, ipBtn1, "settling .inplace-receipt preserves exact DOM node in-place without replaying entrance animation");
  assert.equal(ipBtn2.classList.contains("is-processing"), false, "settled .inplace-receipt returns to calm static bare green paw");
}

console.log("ALL_MSG_PENDING_STATE_VM_TESTS_OK");
})().catch((err) => { console.error(err); process.exit(1); });
`

	out, err := runTopicNodeScript(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("msg pending state VM test failed: %v\n%s", err, string(out))
	}
	t.Log(string(out))
}
