package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func newThinkingTimingTestServer(t *testing.T) (*Server, *Super) {
	t.Helper()
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	herdr := newHerdr(filepath.Join(dir, "missing-herdr.sock"), "devbox", dir)
	herdr.local.conn.dial = func(context.Context) (net.Conn, error) { return nil, errors.New("offline") }
	srv := &Server{
		herdr: herdr,
		token: "test-tok",
		home:  dir,
		web:   fstest.MapFS{},
		auths: newAuth(db, "test-tok"),
	}
	sp := &Super{
		s:    srv,
		db:   db,
		dir:  dir,
		st:   st,
		subs: map[chan struct{}]bool{},
	}
	srv.sup = sp
	return srv, sp
}

func TestRouterThinkingTimingQueuedVsActiveAndReplied(t *testing.T) {
	t.Parallel()

	t.Run("superSay populates Trigger.Entry and exposes QueuedChat while idle without polluting TurnKind", func(t *testing.T) {
		t.Parallel()
		srv, sp := newThinkingTimingTestServer(t)
		handler := srv.Routes()

		payload, _ := json.Marshal(map[string]any{
			"text":          "帮我查下线上状态",
			"client_msg_id": "cid-idle-send-1",
		})
		req := httptest.NewRequest("POST", "/api/super/say", bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer test-tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("POST /api/super/say = %d: %s", rec.Code, rec.Body.String())
		}
		var sayResp struct {
			Entry   string `json:"entry"`
			Trigger string `json:"trigger"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &sayResp); err != nil || sayResp.Entry == "" || sayResp.Trigger == "" {
			t.Fatalf("invalid say response: %s (%v)", rec.Body.String(), err)
		}

		sp.mu.Lock()
		trig := sp.findTriggerLocked(sayResp.Trigger)
		if trig == nil {
			sp.mu.Unlock()
			t.Fatalf("trigger %s not found", sayResp.Trigger)
		}
		gotEntry, gotRef := trig.Entry, trig.Ref
		sp.mu.Unlock()
		if gotEntry != sayResp.Entry || gotRef != sayResp.Entry {
			t.Fatalf("chat trigger Entry=%q Ref=%q, want both %q", gotEntry, gotRef, sayResp.Entry)
		}

		liveIdle := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r0:p0", Kind: "claude", Status: "idle"},
		}
		v := srv.superStateWithLive(liveIdle)
		if v.Router.Status != "idle" || !v.Router.QueuedChat || v.Router.TurnKind != "" || v.Router.Replied {
			t.Fatalf("idle queued chat view = status:%q queued_chat:%v turn_kind:%q replied:%v, want idle/true/empty/false",
				v.Router.Status, v.Router.QueuedChat, v.Router.TurnKind, v.Router.Replied)
		}
	})

	t.Run("background turn stays TurnKind=background while human chat is queued and mid-turn delivery ignores earlier bg reply", func(t *testing.T) {
		t.Parallel()
		srv, sp := newThinkingTimingTestServer(t)
		base := time.Now().Add(-10 * time.Second)
		liveWorking := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r0:p0", Kind: "claude", Status: "working"},
		}

		sp.mu.Lock()
		tBg := sp.ingestLocked("worker", mainThread, "wk-audit", "report from wk-audit:\nall green", "", routerName, "wk-audit")
		tBg.Status = "delivered"
		tBg.At = base
		sp.routerAskedAt = base
		sp.routerAskedChat = false
		sp.routerTurnTriggers = []string{tBg.ID}

		// Human sends U1 while background turn is still running -> queued, NOT delivered yet.
		eU1 := sp.addEntryLocked("user", mainThread, "顺便帮我看下构建时间", "", "")
		eU1.At = base.Add(1 * time.Second)
		tU1 := sp.ingestLocked("chat", mainThread, "you", eU1.Text, "", "", eU1.ID)
		tU1.At = eU1.At
		sp.mu.Unlock()

		v1 := srv.superStateWithLive(liveWorking)
		if v1.Router.TurnKind != "background" || !v1.Router.QueuedChat || v1.Router.Replied {
			t.Fatalf("bg turn + queued chat = turn_kind:%q queued_chat:%v replied:%v, want background/true/false",
				v1.Router.TurnKind, v1.Router.QueuedChat, v1.Router.Replied)
		}

		// Background turn posts an unquoted Calico summary BEFORE tU1 is delivered.
		sp.mu.Lock()
		eBgReply := sp.addEntryLocked("calico", mainThread, "wk-audit 巡检完成，全部通过。", "", "")
		eBgReply.At = base.Add(2 * time.Second)
		sp.mu.Unlock()

		v2 := srv.superStateWithLive(liveWorking)
		if !v2.Router.QueuedChat {
			t.Fatalf("background reply before U1 delivery must keep QueuedChat=true, got %+v", v2.Router)
		}
		if v2.Router.TurnKind == "chat" {
			t.Fatalf("background turn must not masquerade as TurnKind=chat while U1 is still queued: %+v", v2.Router)
		}

		// Now deliver tU1 mid-turn with monotonic entry watermark right after eBgReply.
		sp.mu.Lock()
		tU1.Status = "delivered"
		sp.routerAskedChat = true
		sp.routerTurnTriggers = append(sp.routerTurnTriggers, tU1.ID)
		sp.routerTurnDeliverAfter = map[string]int64{tU1.ID: idNum(eBgReply.ID)}
		sp.mu.Unlock()

		v3 := srv.superStateWithLive(liveWorking)
		if v3.Router.Replied || v3.Router.TurnKind != "chat" || v3.Router.QueuedChat {
			t.Fatalf("after mid-turn U1 delivery, earlier bg reply must NOT mark U1 replied: %+v", v3.Router)
		}

		// Calico now actually answers U1.
		sp.mu.Lock()
		eAns := sp.addEntryLocked("calico", mainThread, "构建总耗时 2 分 18 秒。", "", "")
		eAns.At = base.Add(4 * time.Second)
		sp.mu.Unlock()

		v4 := srv.superStateWithLive(liveWorking)
		if !v4.Router.Replied || v4.Router.TurnKind != "" || v4.Router.QueuedChat {
			t.Fatalf("after real answer to U1, want replied=true turn_kind='' queued_chat=false, got %+v", v4.Router)
		}
	})

	t.Run("rapid-fire batch U1+U2 and piggybacked worker reply stay active until U2 is answered", func(t *testing.T) {
		t.Parallel()
		srv, sp := newThinkingTimingTestServer(t)
		base := time.Now().Add(-10 * time.Second)
		liveWorking := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r0:p0", Kind: "claude", Status: "working"},
		}

		sp.mu.Lock()
		eSpawn := sp.addEntryLocked("event", mainThread, "派出 wk-ci 跑测试", "wk-ci", "spawn")
		eSpawn.At = base
		eU1 := sp.addEntryLocked("user", mainThread, "第一个问题：发版版本号定多少？", "", "")
		eU1.At = base.Add(1 * time.Second)
		tU1 := sp.ingestLocked("chat", mainThread, "you", eU1.Text, "", "", eU1.ID)
		tU1.At = eU1.At
		tU1.Status = "delivered"

		eU2 := sp.addEntryLocked("user", mainThread, "第二个问题：顺便核对下 gzip 预算", "", "")
		eU2.At = base.Add(1500 * time.Millisecond)
		tU2 := sp.ingestLocked("chat", mainThread, "you", eU2.Text, "", "", eU2.ID)
		tU2.At = eU2.At
		tU2.Status = "delivered"

		tWk := sp.ingestLocked("worker", mainThread, "wk-ci", "report from wk-ci:\nCI green", "", routerName, "wk-ci")
		tWk.At = base.Add(1600 * time.Millisecond)
		tWk.Status = "delivered"

		sp.routerAskedAt = base.Add(2 * time.Second)
		sp.routerAskedChat = true
		sp.routerTurnTriggers = []string{tU1.ID, tU2.ID, tWk.ID}
		sp.mu.Unlock()

		// 1) Passive peer-note + worker-quoted reply must NOT hide human thinking.
		sp.mu.Lock()
		ePeer := &Entry{ID: sp.st.nextID("e"), Role: "calico", Thread: mainThread, Text: "好狗友发来知会", At: base.Add(2500 * time.Millisecond), Tone: "peer-note"}
		sp.st.Entries = append(sp.st.Entries, ePeer)
		eWkReply := sp.addEntryReLocked("calico", mainThread, "wk-ci 的测试全部通过了。", "", "", &Quote{Entry: eSpawn.ID, Worker: "wk-ci", Who: "wk-ci", Text: "CI green"})
		eWkReply.At = base.Add(3 * time.Second)
		sp.mu.Unlock()

		vAfterBg := srv.superStateWithLive(liveWorking)
		if vAfterBg.Router.Replied || vAfterBg.Router.TurnKind != "chat" {
			t.Fatalf("peer-note & worker reply must NOT mark U1/U2 replied: %+v", vAfterBg.Router)
		}

		// 2) Calico answers ONLY U1 (explicit --re to U1) -> U2 still unanswered!
		sp.mu.Lock()
		eR1 := sp.addEntryReLocked("calico", mainThread, "版本号定 v0.4.0。", "", "", &Quote{Entry: eU1.ID, Who: "你", Text: eU1.Text})
		eR1.At = base.Add(4 * time.Second)
		sp.mu.Unlock()

		vAfterU1 := srv.superStateWithLive(liveWorking)
		if vAfterU1.Router.Replied || vAfterU1.Router.TurnKind != "chat" {
			t.Fatalf("answering only U1 while U2 is still unanswered in batch must keep TurnKind=chat Replied=false: %+v", vAfterU1.Router)
		}

		// 3) Calico answers U2 (explicit --re to U2) -> both answered!
		sp.mu.Lock()
		eR2 := sp.addEntryReLocked("calico", mainThread, "gzip 预算目前 847 KB，留有余量。", "", "", &Quote{Entry: eU2.ID, Who: "你", Text: eU2.Text})
		eR2.At = base.Add(5 * time.Second)
		sp.mu.Unlock()

		vAfterU2 := srv.superStateWithLive(liveWorking)
		if !vAfterU2.Router.Replied || vAfterU2.Router.TurnKind != "" {
			t.Fatalf("answering both U1 and U2 must set Replied=true TurnKind='': %+v", vAfterU2.Router)
		}
	})

	t.Run("queued follow-up U2 survives U1 reply and pendingAck bridges idle-to-working handoff", func(t *testing.T) {
		t.Parallel()
		srv, sp := newThinkingTimingTestServer(t)
		base := time.Now().Add(-10 * time.Second)
		liveWorking := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r0:p0", Kind: "claude", Status: "working"},
		}
		liveIdle := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r0:p0", Kind: "claude", Status: "idle"},
		}

		sp.mu.Lock()
		eU1 := sp.addEntryLocked("user", mainThread, "第一条", "", "")
		eU1.At = base
		tU1 := sp.ingestLocked("chat", mainThread, "you", eU1.Text, "", "", eU1.ID)
		tU1.At = base
		tU1.Status = "delivered"

		sp.routerAskedAt = base.Add(500 * time.Millisecond)
		sp.routerAskedChat = true
		sp.routerTurnTriggers = []string{tU1.ID}

		// U2 arrives while U1 is still in flight -> sits queued.
		eU2 := sp.addEntryLocked("user", mainThread, "第二条追问", "", "")
		eU2.At = base.Add(1 * time.Second)
		tU2 := sp.ingestLocked("chat", mainThread, "you", eU2.Text, "", "", eU2.ID)
		tU2.At = eU2.At

		// Calico replies to U1 only.
		eR1 := sp.addEntryReLocked("calico", mainThread, "第一条收到。", "", "", &Quote{Entry: eU1.ID, Who: "你", Text: eU1.Text})
		eR1.At = base.Add(2 * time.Second)
		sp.mu.Unlock()

		vSplit := srv.superStateWithLive(liveWorking)
		if !vSplit.Router.Replied || vSplit.Router.TurnKind != "" || !vSplit.Router.QueuedChat {
			t.Fatalf("active U1 replied + queued U2 = replied:%v turn_kind:%q queued_chat:%v, want true/empty/true",
				vSplit.Router.Replied, vSplit.Router.TurnKind, vSplit.Router.QueuedChat)
		}

		// Deliver U2 while herdr pane is still momentarily "idle" (in routerPendingAck).
		sp.mu.Lock()
		tU2.Status = "delivered"
		sp.routerAskedAt = base.Add(3 * time.Second)
		sp.routerAskedChat = true
		sp.routerTurnTriggers = []string{tU2.ID}
		sp.routerTurnDeliverAfter = map[string]int64{tU2.ID: idNum(eR1.ID)}
		sp.routerPendingAck = []pendingRouterDelivery{{
			Seq:         1,
			DeliveredAt: base.Add(3 * time.Second),
			PaneID:      "r0:p0",
			TriggerIDs:  []string{tU2.ID},
		}}
		sp.mu.Unlock()

		vBridge := srv.superStateWithLive(liveIdle)
		if vBridge.Router.Status != "idle" || !vBridge.Router.QueuedChat {
			t.Fatalf("pendingAck handoff while herdr still idle must keep QueuedChat=true: %+v", vBridge.Router)
		}

		// Once Calico replies to U2 even before pendingAck clears, QueuedChat clears immediately.
		sp.mu.Lock()
		eR2 := sp.addEntryReLocked("calico", mainThread, "第二条也处理好了。", "", "", &Quote{Entry: eU2.ID, Who: "你", Text: eU2.Text})
		eR2.At = base.Add(4 * time.Second)
		sp.mu.Unlock()

		vDone := srv.superStateWithLive(liveIdle)
		if vDone.Router.QueuedChat {
			t.Fatalf("answered pendingAck chat trigger must clear QueuedChat: %+v", vDone.Router)
		}
	})

	t.Run("silent option pick trigger ignores original card and marks replied only on post-pick reply", func(t *testing.T) {
		t.Parallel()
		srv, sp := newThinkingTimingTestServer(t)
		base := time.Now().Add(-10 * time.Second)
		liveWorking := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r0:p0", Kind: "claude", Status: "working"},
		}

		sp.mu.Lock()
		eOpt := sp.addEntryLocked("calico", mainThread, "选哪个方案？", "", "")
		eOpt.At = base
		eOpt.Options = []string{"方案 A", "方案 B"}
		eOpt.Pick = &DecisionPick{State: "picked", Text: "方案 A", At: base.Add(2 * time.Second)}
		tPick := sp.ingestLocked("chat", mainThread, "you", "方案 A", "", "", eOpt.ID)
		tPick.At = base.Add(2 * time.Second)
		tPick.Status = "delivered"
		sp.routerAskedAt = base.Add(2100 * time.Millisecond)
		sp.routerAskedChat = true
		sp.routerTurnTriggers = []string{tPick.ID}
		sp.mu.Unlock()

		vBefore := srv.superStateWithLive(liveWorking)
		if vBefore.Router.Replied || vBefore.Router.TurnKind != "chat" {
			t.Fatalf("original option card must not count as answering pick trigger: %+v", vBefore.Router)
		}

		sp.mu.Lock()
		eAns := sp.addEntryReLocked("calico", mainThread, "好，按方案 A 推进。", "", "", &Quote{Entry: eOpt.ID, Who: "你选择了", Text: "「方案 A」"})
		eAns.At = base.Add(3 * time.Second)
		sp.mu.Unlock()

		vAfter := srv.superStateWithLive(liveWorking)
		if !vAfter.Router.Replied || vAfter.Router.TurnKind != "" {
			t.Fatalf("post-pick reply must mark pick trigger replied: %+v", vAfter.Router)
		}
	})
}

func TestRouterStandaloneBackgroundOverwriteAndBridging(t *testing.T) {
	ctx := context.Background()

	t.Run("unmatched chat turn overwritten by standalone background batch on idle/done/stale once ACK converged", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			liveStatus  string
			routerStale bool
		}{
			{name: "idle", liveStatus: "idle", routerStale: false},
			{name: "done", liveStatus: "done", routerStale: false},
			{name: "stale_working", liveStatus: "working", routerStale: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				srv, sp, mock, logPath := newRouterAckTestEnv(t, "claude", "idle", "❯ \n", true)
				mock.onPrompt = func(_ int, _, text string) {
					appendRouterUserLog(t, logPath, text, time.Now())
				}

				// Seed an unmatched prior chat turn whose delivery ACK already converged.
				sp.mu.Lock()
				eOld := sp.addEntryLocked("user", mainThread, "之前的未匹配消息", "", "")
				eOld.At = time.Now().Add(-3 * time.Second)
				tChat := sp.ingestLocked("chat", mainThread, "you", eOld.Text, "", "", eOld.ID)
				tChat.Status = "delivered"
				tChat.At = eOld.At
				sp.routerAskedAt = time.Now().Add(-2 * time.Second) // <4s so routerSettled would not clear before deliver
				sp.routerAskedChat = true
				sp.routerTurnTriggers = []string{tChat.ID}
				sp.routerPendingAck = nil

				// Enqueue a standalone background worker report.
				tBg := sp.ingestLocked("worker", mainThread, "wk-audit", "report from wk-audit:\nall green", "", routerName, "wk-audit")
				sp.mu.Unlock()

				liveBefore := liveAgent{Name: routerName, Pane: "r1:p1", Kind: "claude", Status: tc.liveStatus, Session: mock.session}
				sp.deliverWithLive(ctx, routerName, []*Trigger{tBg}, &liveBefore, tc.routerStale)

				sp.mu.Lock()
				askedChat := sp.routerAskedChat
				turnTrigs := append([]string(nil), sp.routerTurnTriggers...)
				ackLen := len(sp.routerPendingAck)
				sp.mu.Unlock()

				if askedChat {
					t.Fatalf("%s: standalone background batch leaked prior chat attribution (routerAskedChat=true, triggers=%v)", tc.name, turnTrigs)
				}
				if len(turnTrigs) != 1 || turnTrigs[0] != tBg.ID {
					t.Fatalf("%s: routerTurnTriggers = %v, want [%s]", tc.name, turnTrigs, tBg.ID)
				}
				if ackLen != 1 {
					t.Fatalf("%s: expected new batch tracked in routerPendingAck (len=1), got %d", tc.name, ackLen)
				}

				liveWorking := map[string]liveAgent{
					routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "working"},
				}
				v := srv.superStateWithLive(liveWorking)
				if v.Router.TurnKind != "background" || v.Router.Replied || v.Router.QueuedChat {
					t.Fatalf("%s: working view after standalone bg batch = turn_kind:%q replied:%v queued_chat:%v, want background/false/false",
						tc.name, v.Router.TurnKind, v.Router.Replied, v.Router.QueuedChat)
				}
			})
		}
	})

	t.Run("pending ACK bridge preserved when previous chat batch has not converged yet", func(t *testing.T) {
		srv, sp, mock, logPath := newRouterAckTestEnv(t, "claude", "idle", "❯ \n", true)
		mock.onPrompt = func(_ int, _, text string) {
			appendRouterUserLog(t, logPath, text, time.Now())
		}

		sp.mu.Lock()
		eChat := sp.addEntryLocked("user", mainThread, "帮我看下构建", "", "")
		tChat := sp.ingestLocked("chat", mainThread, "you", eChat.Text, "", "", eChat.ID)
		tChat.Status = "delivered"
		sp.routerAskedAt = time.Now().Add(-500 * time.Millisecond)
		sp.routerAskedChat = true
		sp.routerTurnTriggers = []string{tChat.ID}
		sp.routerPendingAck = []pendingRouterDelivery{{
			Seq:         1,
			DeliveredAt: sp.routerAskedAt,
			PaneID:      "r1:p1",
			TriggerIDs:  []string{tChat.ID},
		}}
		tBg := sp.ingestLocked("worker", mainThread, "wk-bg", "report from wk-bg:\nok", "", routerName, "wk-bg")
		sp.mu.Unlock()

		liveIdle := liveAgent{Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "idle", Session: mock.session}
		sp.deliverWithLive(ctx, routerName, []*Trigger{tBg}, &liveIdle, false)

		sp.mu.Lock()
		askedChat := sp.routerAskedChat
		turnTrigs := append([]string(nil), sp.routerTurnTriggers...)
		ackLen := len(sp.routerPendingAck)
		sp.mu.Unlock()

		if !askedChat || ackLen != 2 || len(turnTrigs) != 2 {
			t.Fatalf("pending ACK bridge must keep prior chat turn & ACK queue intact: askedChat=%v ackLen=%d trigs=%v", askedChat, ackLen, turnTrigs)
		}
		v := srv.superStateWithLive(map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "working"},
		})
		if v.Router.TurnKind != "chat" || v.Router.Replied {
			t.Fatalf("working view with unacked chat batch = %+v, want turn_kind=chat replied=false", v.Router)
		}
	})

	t.Run("background turn plus queued human chat promotes to real chat on mid-turn delivery", func(t *testing.T) {
		srv, sp, mock, logPath := newRouterAckTestEnv(t, "claude", "idle", "❯ \n", true)
		mock.onPrompt = func(_ int, _, text string) {
			appendRouterUserLog(t, logPath, text, time.Now())
		}

		// 1) Deliver standalone background batch while idle.
		tBg := sp.Ingest("worker", mainThread, "wk-scan", "report from wk-scan:\nready", "", routerName, "wk-scan")
		sp.tick(ctx)
		mock.setStatusScreen("working", "✻ Working…")
		sp.tick(ctx) // confirms background ACK via transcript-id

		vBg := srv.superStateWithLive(map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "working"},
		})
		if vBg.Router.TurnKind != "background" || vBg.Router.QueuedChat {
			t.Fatalf("pure background turn = %+v, want turn_kind=background queued_chat=false", vBg.Router)
		}

		// 2) Human sends a chat message while background turn is working -> queued_chat=true, TurnKind stays background.
		sp.mu.Lock()
		eU := sp.addEntryLocked("user", mainThread, "现在状态怎么样？", "", "")
		tU := sp.ingestLocked("chat", mainThread, "you", eU.Text, "", "", eU.ID)
		sp.mu.Unlock()

		vQueued := srv.superStateWithLive(map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "working"},
		})
		if vQueued.Router.TurnKind != "background" || !vQueued.Router.QueuedChat {
			t.Fatalf("bg turn with queued chat = %+v, want turn_kind=background queued_chat=true", vQueued.Router)
		}

		// 3) Deliver human chat mid-turn -> promotes active turn to real TurnKind="chat" and keeps both triggers.
		liveWorking := liveAgent{Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "working", Session: mock.session}
		sp.deliverWithLive(ctx, routerName, []*Trigger{tU}, &liveWorking, false)

		vChat := srv.superStateWithLive(map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "working"},
		})
		if vChat.Router.TurnKind != "chat" || vChat.Router.Replied || vChat.Router.QueuedChat {
			t.Fatalf("after mid-turn chat delivery = %+v, want turn_kind=chat replied=false queued_chat=false", vChat.Router)
		}
		sp.mu.Lock()
		trigs := append([]string(nil), sp.routerTurnTriggers...)
		sp.mu.Unlock()
		if len(trigs) != 2 || trigs[0] != tBg.ID || trigs[1] != tU.ID {
			t.Fatalf("mid-turn delivery should keep bg+chat triggers, got %v", trigs)
		}
	})

	t.Run("pure background triggers stay TurnKind=background even if stale routerAskedChat leaks, and chat requeue resets askedChat", func(t *testing.T) {
		srv, sp, mock, _ := newRouterAckTestEnv(t, "claude", "working", "✻ Working…", true)
		base := time.Now().Add(-5 * time.Second)

		sp.mu.Lock()
		tTimer := sp.ingestLocked("timer", mainThread, "tm-patrol", "hourly patrol", "", routerName, "tm-patrol")
		tTimer.Status = "delivered"
		tTimer.At = base
		tSystem := sp.ingestLocked("system", mainThread, "routine:daily", "daily summary", "", routerName, "routine:daily")
		tSystem.Status = "delivered"
		tSystem.At = base
		// Simulate stale routerAskedChat / routerRetryWasChat left behind from an earlier turn.
		sp.routerAskedAt = base
		sp.routerAskedChat = true
		sp.routerRetryWasChat = true
		sp.routerTurnTriggers = []string{tTimer.ID, tSystem.ID}
		sp.mu.Unlock()

		vWork := srv.superStateWithLive(map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "working"},
		})
		if vWork.Router.TurnKind != "background" || vWork.Router.QueuedChat {
			t.Fatalf("pure background working with stale askedChat = %+v, want turn_kind=background queued_chat=false", vWork.Router)
		}

		vStart := srv.superStateWithLive(map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "starting"},
		})
		if vStart.Router.TurnKind != "background" || vStart.Router.QueuedChat {
			t.Fatalf("pure background starting with stale askedChat = %+v, want turn_kind=background queued_chat=false", vStart.Router)
		}

		// Mixed batch where the human chat trigger is requeued after exhausted delivery retries:
		// remaining background trigger must reset sp.routerAskedChat to false.
		sp.mu.Lock()
		eU := sp.addEntryLocked("user", mainThread, "临时插一条", "", "")
		tChat := sp.ingestLocked("chat", mainThread, "you", eU.Text, "", "", eU.ID)
		tChat.Status = "delivered"
		sp.routerTurnTriggers = []string{tTimer.ID, tChat.ID}
		sp.routerAskedChat = true
		sp.routerPendingAck = []pendingRouterDelivery{{
			Seq:         99,
			DeliveredAt: time.Now().Add(-30 * time.Second),
			PaneID:      "r1:p1",
			Kind:        "claude",
			TriggerIDs:  []string{tChat.ID},
			Attempts:    maxRouterDeliveryRetries,
		}}
		sp.mu.Unlock()

		mock.setStatusScreen("idle", "❯ \n")
		sp.verifyRouterPendingAck(ctx, map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r1:p1", Kind: "claude", Status: "idle"},
		}, false, time.Now())
		sp.mu.Lock()
		askedAfterRequeue := sp.routerAskedChat
		remTrigs := append([]string(nil), sp.routerTurnTriggers...)
		sp.mu.Unlock()
		if askedAfterRequeue {
			t.Fatalf("expected routerAskedChat=false after requeuing only chat trigger, remaining=%v", remTrigs)
		}
		if len(remTrigs) != 1 || remTrigs[0] != tTimer.ID {
			t.Fatalf("expected remaining trigger [%s], got %v", tTimer.ID, remTrigs)
		}
	})

	t.Run("external forwarded human message (e.g. Feishu with Via/SourceLabel) preserves TurnKind=chat and QueuedChat=true", func(t *testing.T) {
		srv, sp := newThinkingTimingTestServer(t)
		base := time.Now().Add(-5 * time.Second)
		liveWorking := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r0:p0", Kind: "claude", Status: "working"},
		}
		liveIdle := map[string]liveAgent{
			routerName: {Name: routerName, Pane: "r0:p0", Kind: "claude", Status: "idle"},
		}

		sp.mu.Lock()
		eVia := &Entry{
			ID: sp.st.nextID("e"), Role: "user", Thread: mainThread,
			Text: "飞书转发来的消息，帮我查下状态", At: base,
			Channel: "feishu", SourceLabel: "Via Feishu",
		}
		sp.st.Entries = append(sp.st.Entries, eVia)
		tVia := sp.ingestLocked("chat", mainThread, "feishu", eVia.Text, "", "", eVia.ID)
		tVia.Channel = "feishu"
		tVia.SourceLabel = "Via Feishu"
		tVia.At = base
		sp.mu.Unlock()

		vQueued := srv.superStateWithLive(liveIdle)
		if !vQueued.Router.QueuedChat {
			t.Fatalf("Feishu-forwarded human chat must set QueuedChat=true while queued, got %+v", vQueued.Router)
		}

		sp.mu.Lock()
		tVia.Status = "delivered"
		sp.routerAskedAt = base.Add(500 * time.Millisecond)
		sp.routerAskedChat = true
		sp.routerTurnTriggers = []string{tVia.ID}
		sp.mu.Unlock()

		vWork := srv.superStateWithLive(liveWorking)
		if vWork.Router.TurnKind != "chat" || vWork.Router.Replied {
			t.Fatalf("Feishu-forwarded human chat turn must preserve TurnKind=chat Replied=false, got %+v", vWork.Router)
		}
	})
}

func TestThinkingTimingAndConfirmClearJS(t *testing.T) {
	t.Parallel()
	requireNode(t)
	script := `
const fs = require("fs");
const vm = require("vm");
const assert = require("assert/strict");

const i18nSrc = fs.readFileSync("web/i18n.js", "utf8");
const webAppSrc = require("./scripts/web-bundle.cjs").readWebAppJS();

async function runSuite(label, appSrc) {
  let fakeNow = 1700000000000;
  let timerSeq = 1;
  const timers = new Map();
  const fakeSetTimeout = (fn, ms = 0) => {
    const id = timerSeq++;
    timers.set(id, { id, fn, ms: Number(ms) || 0, due: fakeNow + (Number(ms) || 0), cancelled: false });
    return id;
  };
  const fakeClearTimeout = (id) => {
    const t = timers.get(id);
    if (t) { t.cancelled = true; timers.delete(id); }
  };
  const activeTimers = (ms = null) => [...timers.values()].filter((t) => !t.cancelled && (ms === null || t.ms === ms));
  const fireTimer = (t) => {
    if (!t || t.cancelled) return;
    t.cancelled = true;
    timers.delete(t.id);
    fakeNow = Math.max(fakeNow, t.due);
    t.fn();
  };
  const advanceMs = (delta) => {
    const target = fakeNow + delta;
    while (true) {
      const next = [...timers.values()].filter((t) => !t.cancelled && t.due <= target).sort((a, b) => a.due - b.due)[0];
      if (!next) break;
      fireTimer(next);
    }
    fakeNow = target;
  };

  function makeClassList(el) {
    const set = new Set();
    return {
      add: (...cs) => { cs.forEach((c) => c && set.add(c)); el._clsSync?.(); },
      remove: (...cs) => { cs.forEach((c) => set.delete(c)); el._clsSync?.(); },
      toggle: (c, f) => { const on = f === undefined ? !set.has(c) : !!f; if (on) set.add(c); else set.delete(c); el._clsSync?.(); return on; },
      contains: (c) => set.has(c),
      toString: () => [...set].join(" "),
    };
  }

  let docActiveElement = null;
  function makeEl(id = "", tag = "DIV") {
    const attrs = new Map();
    const listeners = new Map();
    const el = {
      id, tagName: tag.toUpperCase(), hidden: false, disabled: false, open: false,
      value: "", _textContent: "", _innerHTML: "", _className: "", title: "",
      style: { setProperty() {}, removeProperty() {}, getPropertyValue: () => "" }, dataset: {},
      children: [], selectedOptions: [], options: [],
      parentElement: null, parentNode: null,
      scrollTop: 0, scrollLeft: 0, scrollHeight: 1000, clientHeight: 500,
      offsetWidth: 400, offsetHeight: 40, offsetParent: {}, isConnected: true,
      get firstElementChild() { return el.children[0] || null; },
      get lastElementChild() { return el.children[el.children.length - 1] || null; },
      get nextElementSibling() {
        if (!el.parentNode) return null;
        const i = el.parentNode.children.indexOf(el);
        return i >= 0 ? (el.parentNode.children[i + 1] || null) : null;
      },
      get previousElementSibling() {
        if (!el.parentNode) return null;
        const i = el.parentNode.children.indexOf(el);
        return i > 0 ? (el.parentNode.children[i - 1] || null) : null;
      },
      get className() { return el._className; },
      set className(v) { el._className = String(v ?? ""); },
      get textContent() {
        if (el.children.length) return el.children.map((c) => c.textContent).join("");
        return el._textContent;
      },
      set textContent(v) {
        el.children = [];
        el._textContent = String(v ?? "");
        el._innerHTML = el._textContent;
      },
      get innerHTML() { return el._innerHTML; },
      set innerHTML(v) {
        const s = String(v ?? "");
        el._innerHTML = s;
        el.children = [];
        if (el.id === "super-working" && s.includes("wk-t")) {
          const av = makeEl("", "SPAN"); av.className = "avatar";
          const wrap = makeEl("", "SPAN"); wrap.className = "wk-wrap";
          const txt = makeEl("", "SPAN"); txt.className = "wk-t";
          const m = s.match(/<span class="wk-t">([\s\S]*?)<\/span>/);
          txt._textContent = m ? m[1] : "";
          wrap.append(txt);
          el.append(av, wrap);
        } else {
          el._textContent = s.replace(/<[^>]+>/g, "");
        }
      },
      setAttribute(k, v) { attrs.set(k, String(v)); if (k === "title") el.title = String(v); },
      getAttribute(k) { return attrs.has(k) ? attrs.get(k) : null; },
      removeAttribute(k) { attrs.delete(k); },
      hasAttribute(k) { return attrs.has(k); },
      addEventListener(t, fn) { if (!listeners.has(t)) listeners.set(t, []); listeners.get(t).push(fn); },
      removeEventListener() {},
      append(...ns) {
        for (const n of ns) {
          if (n && typeof n === "object") {
            if (n.parentNode && n.parentNode !== el) n.remove?.();
            n.parentNode = n.parentElement = el;
            n.isConnected = true;
            el.children.push(n);
          }
        }
      },
      appendChild(n) { el.append(n); return n; },
      prepend(...ns) { for (const n of ns) if (n && typeof n === "object") { n.parentNode = n.parentElement = el; el.children.unshift(n); } },
      insertBefore(n) { el.append(n); return n; },
      removeChild(n) { const i = el.children.indexOf(n); if (i >= 0) { el.children.splice(i, 1); n.parentNode = n.parentElement = null; n.isConnected = false; } return n; },
      remove() {
        if (el.parentNode) el.parentNode.removeChild(el);
        el.isConnected = false;
      },
      replaceChildren(...ns) { el.children = []; el.append(...ns); },
      dispatch(t, ev = {}) {
        const e = Object.assign({ type: t, target: el, preventDefault() {}, stopPropagation() {}, composedPath: () => [el] }, ev);
        for (const fn of listeners.get(t) || []) fn(e);
        return e;
      },
      focus() { docActiveElement = el; },
      blur() { if (docActiveElement === el) docActiveElement = null; },
      closest() { return null; },
      matches() { return false; },
      contains(x) {
        if (!x) return false;
        if (x === el) return true;
        return el.children.some((c) => c.contains?.(x));
      },
      showPopover() { el._popoverOpen = true; },
      hidePopover() { el._popoverOpen = false; },
      _qs: Object.create(null),
      querySelector(sel) {
        if (!sel || sel === "dialog[open]") return null;
        if (sel.startsWith("#")) return getEl(sel);
        if (sel.startsWith(".")) {
          const want = sel.slice(1).split(".")[0];
          const dfs = (node) => {
            for (const c of node.children || []) {
              const cls = String(c.className || "").split(/\s+/);
              if (cls.includes(want) || c.classList?.contains(want)) return c;
              const sub = dfs(c);
              if (sub) return sub;
            }
            return null;
          };
          const hit = dfs(el);
          if (hit) return hit;
        }
        return null;
      },
      querySelectorAll() { return []; },
      getBoundingClientRect: () => ({ top: 600, bottom: 640, left: 0, right: 400, width: 400, height: 40 }),
      scrollTo(o) { if (o && typeof o.top === "number") el.scrollTop = o.top; },
    };
    el.classList = makeClassList(el);
    for (const _k of ["parentNode", "parentElement"]) Object.defineProperty(el, _k, Object.prototype.hasOwnProperty.call(el, _k) ? { enumerable: false } : { value: null, writable: true, enumerable: false, configurable: true });
    Object.defineProperty(el, Symbol.for("nodejs.util.inspect.custom"), { value: () => "<DomNode " + (el.tagName || "") + (el.id ? "#" + el.id : "") + ">", enumerable: false, configurable: true });
    return el;
  }

  const els = new Map();
  const getEl = (sel) => {
    if (!els.has(sel)) {
      const e = makeEl(sel.replace(/^#/, ""));
      e.parentElement = makeEl("parent");
      els.set(sel, e);
    }
    return els.get(sel);
  };
  for (const [formSel, inputSel] of [["#super-composer", "#super-input"], ["#composer", "#input"], ["#x-composer", "#x-input"], ["#td-composer", "#td-input"]]) {
    const f = getEl(formSel);
    const origQs = f.querySelector;
    f.querySelector = (s) => {
      if (s === "textarea") return getEl(inputSel);
      if (s === ".send" || s === ".files" || s === ".attach" || s === 'input[type="file"]') return getEl(formSel + " " + s);
      return origQs(s);
    };
  }
  const threadEl = getEl("#super-thread");
  const scroller = makeEl("scroller");
  scroller.scrollTop = 500;
  scroller.scrollHeight = 1000;
  scroller.clientHeight = 500;
  threadEl.parentElement = scroller;
  getEl("#super-working").hidden = true;
  getEl("#thread-drawer").hidden = true;
  getEl("#thread-scrim").hidden = true;
  getEl("#file-view").hidden = true;
  getEl("#login").hidden = true;
  getEl("#app").hidden = false;

  let sayDeferred = null;
  let sayFailNext = false;
  let saySeq = 100;
  const storage = new Map();
  const localStorage = {
    getItem: (k) => (storage.has(k) ? storage.get(k) : null),
    setItem: (k, v) => storage.set(k, String(v)),
    removeItem: (k) => storage.delete(k),
  };

  const sandbox = {
    console,
    setTimeout: fakeSetTimeout,
    clearTimeout: fakeClearTimeout,
    setInterval: () => 1,
    clearInterval() {},
    requestAnimationFrame: (fn) => { fn(fakeNow); return 1; },
    cancelAnimationFrame() {},
    Promise, Map, Set, WeakMap, Array, Object, Number, String, Boolean, JSON, Math,
    Date: Object.assign(function (...a) { return a.length ? new Date(...a) : new Date(fakeNow); }, { now: () => fakeNow, parse: Date.parse, UTC: Date.UTC }),
    RegExp, Error, TypeError, Uint8Array, Intl, URLSearchParams, URL,
    TextEncoder, TextDecoder, AbortController, encodeURIComponent, decodeURIComponent,
    Event: typeof Event !== "undefined" ? Event : class { constructor(t) { this.type = t; } },
    CustomEvent: typeof CustomEvent !== "undefined" ? CustomEvent : class { constructor(t, o) { this.type = t; this.detail = o?.detail; } },
    getComputedStyle: () => ({ getPropertyValue: () => "" }),
    ResizeObserver: class { observe() {} unobserve() {} disconnect() {} },
    IntersectionObserver: class { observe() {} unobserve() {} disconnect() {} },
    MutationObserver: class { observe() {} disconnect() {} },
    HTMLDialogElement: { prototype: {} },
    performance: { now: () => fakeNow },
    CSS: { escape: (s) => String(s || ""), supports: () => true },
    location: { hash: "#/calico", origin: "http://127.0.0.1:7788", href: "http://127.0.0.1:7788/#/calico", pathname: "/", search: "", protocol: "http:", host: "127.0.0.1:7788" },
    history: { state: { calicoIdx: 0 }, replaceState() {}, pushState() {} },
    navigator: {
      language: "zh-CN",
      userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)",
      clipboard: { writeText: async () => {} },
      setAppBadge: () => Promise.resolve(),
      clearAppBadge: () => Promise.resolve(),
    },
    localStorage,
    sessionStorage: localStorage,
    matchMedia: () => ({ matches: false, addEventListener() {} }),
    fetch: async (url, init = {}) => {
      const mk = (d, status = 200) => ({ ok: status >= 200 && status < 300, status, headers: { get: () => "application/json" }, json: async () => d, text: async () => JSON.stringify(d) });
      if (url === "/api/super/say") {
        if (sayFailNext) {
          sayFailNext = false;
          return mk({ error: "network down" }, 500);
        }
        if (sayDeferred) {
          const p = sayDeferred.promise;
          sayDeferred = null;
          return await p;
        }
        const id = "e" + (++saySeq);
        return mk({ entry: id, trigger: "t" + saySeq });
      }
      if (url === "/api/super/read" || url === "/api/super/typing" || url === "/api/super/seen") return mk({ ok: true });
      return mk({}, 401);
    },
    EventSource: function () { return { addEventListener() {}, close() {} }; },
    document: {
      documentElement: makeEl("html", "HTML"),
      body: makeEl("body", "BODY"),
      hidden: false,
      title: "Calico",
      get activeElement() { return docActiveElement; },
      set activeElement(v) { docActiveElement = v; },
      head: makeEl("head", "HEAD"),
      hasFocus: () => true,
      querySelector: (sel) => (sel === "dialog[open]" ? null : getEl(sel)),
      querySelectorAll: () => [],
      getElementById: (id) => getEl("#" + id),
      createElement: (tag) => makeEl("", tag),
      createDocumentFragment: () => makeEl("frag", "FRAGMENT"),
      addEventListener() {},
      removeEventListener() {},
    },
    addEventListener() {}, removeEventListener() {}, dispatchEvent() { return true; },
    innerWidth: 1280, innerHeight: 860,
  };
  sandbox.window = sandbox;
  sandbox.globalThis = sandbox;

  const hook = [
    "globalThis.__T = {",
    "  setSup: (s) => { sup = normSup(s); liveSuperSynced = true; hydratedFromCache = false; },",
    "  applyLiveSuper,",
    "  setState: (st) => { localState = st; state = mergedState(); },",
    "  setView: (v) => { view = v; },",
    "  renderSuper, renderSide, renderPendingBar, syncNavPendingBadge,",
    "  chpHeadState, renderCalicoHead,",
    "  sendSuper, toast, dismissBlockedToast, notifyTransitions,",
    "  blockedAskPendingItems, unifiedPendingCount, syncSuperAskFromLive,",
    "  getPendingSays: () => pendingSays,",
    "  getSuperBusyShown: () => superBusyShown,",
    "};",
  ].join("\n");
  const idx = appSrc.lastIndexOf("})();");
  assert.ok(idx > 0);
  const ctx = vm.createContext(sandbox);
  vm.runInContext(i18nSrc, ctx);
  vm.runInContext(appSrc.slice(0, idx) + hook + appSrc.slice(idx), ctx, { filename: label });
  const T = sandbox.__T;
  sandbox.CalicoI18n.setLang("zh");
  T.setView("calico");

  const wkEl = getEl("#super-working");
  const toastsEl = getEl("#toasts");
  const zhQuips = new Set(Object.entries(sandbox.CalicoI18n.D.zh).filter(([k]) => k.startsWith("calico.banner.wk.")).map(([, v]) => v));

  // ── Scenario A: Idle Web send -> 0ms received stage -> queued_chat handoff -> 180ms sustained working -> rotation -> 0ms hide ──
  const baseEntries = [{ id: "e1", role: "calico", text: "你好，有什么需要帮忙？", at: new Date(fakeNow - 60000).toISOString() }];
  T.setSup({ router: { alive: true, status: "idle" }, entries: baseEntries, workers: [], pending: [], pinned: [] });
  T.renderSuper({ immediate: true });
  assert.equal(wkEl.hidden, true, label + ": idle chat starts with #super-working hidden");

  let resolveSay;
  sayDeferred = {
    promise: new Promise((res) => {
      resolveSay = () => res({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ entry: "e2", trigger: "t2" }), text: async () => '{"entry":"e2","trigger":"t2"}' });
    }),
  };
  const sendP = T.sendSuper("帮我查一下部署日志", null, false, "cid-a1");
  // Synchronously at t=0ms (before POST returns): received stage is IMMEDIATELY mounted with ZERO gap and NO rotation yet!
  assert.equal(wkEl.hidden, false, label + ": Web idle send must show #super-working immediately at t=0ms");
  assert.equal(wkEl.textContent, "耳朵一动，收到了…", label + ": initial handoff copy must be received stage");
  assert.equal(activeTimers(3500).length, 0, label + ": received stage must NOT start 3.5s quip rotation yet");
  assert.equal(sandbox.document.documentElement.classList.contains("is-idle"), false, label + ": html.is-idle cleared immediately on send");
  const avatarNode = wkEl.querySelector(".avatar");

  // POST resolves + SSE arrives during ~1s debounce with router.queued_chat=true while status is still idle.
  resolveSay();
  await sendP;
  const entriesWithU1 = [...baseEntries, { id: "e2", role: "user", text: "帮我查一下部署日志", client_msg_id: "cid-a1", at: new Date(fakeNow).toISOString() }];
  T.applyLiveSuper({ router: { alive: true, status: "idle", queued_chat: true }, entries: entriesWithU1, workers: [], pending: [], pinned: [] });
  assert.equal(wkEl.hidden, false, label + ": queued_chat SSE keeps #super-working continuously visible");
  assert.equal(wkEl.textContent, "耳朵一动，收到了…", label + ": queued_chat SSE keeps received stage steady");
  assert.equal(wkEl.querySelector(".avatar"), avatarNode, label + ": avatar node reused without flicker across handoff");
  assert.equal(activeTimers(3500).length, 0, label + ": still no quip rotation while queued");

  // Backend delivers & herdr enters working (turn_kind="chat"): holds received copy during 180ms sustained check, then smoothly starts rotating!
  T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "chat", queued_chat: false }, entries: entriesWithU1, workers: [], pending: [], pinned: [] });
  assert.equal(wkEl.hidden, false, label + ": stays visible during 180ms sustained-working promotion");
  assert.equal(wkEl.textContent, "耳朵一动，收到了…", label + ": holds received copy until sustained working confirmed");
  assert.equal(activeTimers(3500).length, 0, label + ": rotation waits for sustained working (180ms)");
  assert.ok(activeTimers(180).length >= 1, label + ": 180ms promotion timer armed");

  advanceMs(180);
  assert.equal(wkEl.hidden, false, label + ": still visible after 180ms promotion");
  assert.ok(zhQuips.has(wkEl.textContent), label + ": after sustained working, rotates into playful quip: " + wkEl.textContent);
  assert.equal(wkEl.querySelector(".avatar"), avatarNode, label + ": avatar node stays stable on quip promotion");
  assert.ok(activeTimers(3500).length >= 1, label + ": 3.5s rotation timer started only after sustained working");

  // Calico replies -> 0ms hide!
  const entriesWithR1 = [...entriesWithU1, { id: "e3", role: "calico", text: "日志正常，无报错。", at: new Date(fakeNow + 10).toISOString() }];
  T.applyLiveSuper({ router: { alive: true, status: "working", replied: true, queued_chat: false }, entries: entriesWithR1, workers: [], pending: [], pinned: [] });
  assert.equal(wkEl.hidden, true, label + ": hides immediately (0ms) once Calico answers");
  assert.equal(activeTimers(3500).length, 0, label + ": rotation timer cleared on hide");

  // Asleep router send -> immediately shows waking copy in #super-working without duplicate waking toast,
  // then seamlessly transitions asleep+queued -> starting -> working -> reply!
  toastsEl.replaceChildren();
  T.setSup({ router: { alive: false, status: "asleep" }, entries: entriesWithR1, workers: [], pending: [], pinned: [] });
  T.renderSuper({ immediate: true });
  await T.sendSuper("唤醒一下", null, false, "cid-wake-1");
  assert.equal(wkEl.hidden, false, label + ": asleep send mounts waking row at 0ms");
  assert.equal(wkEl.textContent, "Calico 正在醒来…", label + ": asleep send displays waking copy");
  assert.equal(toastsEl.children.length, 0, label + ": main view waking row suppresses duplicate waking toast");
  const entriesWithWakeU = [...entriesWithR1, { id: "e101", role: "user", text: "唤醒一下", client_msg_id: "cid-wake-1", at: new Date(fakeNow).toISOString() }];
  T.applyLiveSuper({ router: { alive: false, status: "starting", turn_kind: "chat", queued_chat: true }, entries: entriesWithWakeU, workers: [], pending: [], pinned: [] });
  assert.equal(wkEl.hidden, false, label + ": starting keeps waking row visible");
  assert.equal(wkEl.textContent, "Calico 正在醒来…", label + ": starting copy stays steady");
  const entriesWithWakeR = [...entriesWithWakeU, { id: "e102", role: "calico", text: "我醒啦。", at: new Date(fakeNow + 20).toISOString() }];
  T.applyLiveSuper({ router: { alive: true, status: "idle", replied: false, queued_chat: false }, entries: entriesWithWakeR, workers: [], pending: [], pinned: [] });
  assert.equal(wkEl.hidden, true, label + ": hides immediately once awakened Calico replies");

  // Send failure immediately rolls back local received row (0ms)!
  T.setSup({ router: { alive: true, status: "idle" }, entries: entriesWithWakeR, workers: [], pending: [], pinned: [] });
  T.renderSuper({ immediate: true });
  assert.equal(wkEl.hidden, true, label + ": idle before failed-send test starts hidden");
  sayFailNext = true;
  await assert.rejects(() => T.sendSuper("会失败的消息", null, false, "cid-fail-1"));
  assert.equal(wkEl.hidden, true, label + ": failed send clears #super-working immediately");

  // Paused router send does NOT show #super-working!
  T.setSup({ router: { alive: true, status: "idle" }, paused: true, entries: entriesWithWakeR, workers: [], pending: [], pinned: [] });
  T.renderSuper({ immediate: true });
  await T.sendSuper("暂停中发一条", null, false, "cid-pause-1");
  assert.equal(wkEl.hidden, true, label + ": paused router stays silent on send");
  const entriesAfterPause = [...entriesWithWakeR, { id: "e103", role: "user", text: "暂停中发一条", client_msg_id: "cid-pause-1", at: new Date(fakeNow + 30).toISOString() }];
  T.applyLiveSuper({ router: { alive: true, status: "idle", queued_chat: true }, paused: true, entries: entriesAfterPause, workers: [], pending: [], pinned: [] });
  assert.equal(wkEl.hidden, true, label + ": paused router keeps #super-working hidden even with queued_chat=true");
  const entriesWithR1Done = [...entriesAfterPause, { id: "e104", role: "calico", text: "恢复后已处理。", at: new Date(fakeNow + 40).toISOString() }];
  T.applyLiveSuper({ router: { alive: true, status: "idle", queued_chat: false }, paused: false, entries: entriesWithR1Done, workers: [], pending: [], pinned: [] });
  assert.equal(wkEl.hidden, true, label + ": clean idle baseline before Scenario B");

  // ── Scenario B: Rapid-fire + background turn interleaving ──
  // B1: Background silent turn alone stays hidden.
  T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "background", queued_chat: false }, entries: entriesWithR1Done, workers: [], pending: [], pinned: [] });
  advanceMs(250);
  assert.equal(wkEl.hidden, true, label + ": silent background turn stays hidden");

  // B2: Human sends U2 during background turn -> shows non-rotating received stage even if bg posts a reply!
  const entriesBgQueued = [...entriesWithR1Done, { id: "e4", role: "user", text: "顺便看下内存", at: new Date(fakeNow).toISOString() }];
  T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "background", queued_chat: true }, entries: entriesBgQueued, workers: [], pending: [], pinned: [] });
  assert.equal(wkEl.hidden, false, label + ": queued chat during background turn shows #super-working");
  assert.equal(wkEl.textContent, "耳朵一动，收到了…", label + ": queued chat during bg turn stays in received stage");
  assert.equal(activeTimers(3500).length, 0, label + ": does not rotate during background turn");

  const entriesBgReplied = [...entriesBgQueued, { id: "e5", role: "calico", text: "后台巡检完成。", at: new Date(fakeNow + 10).toISOString() }];
  T.applyLiveSuper({ router: { alive: true, status: "working", replied: true, queued_chat: true }, entries: entriesBgReplied, workers: [], pending: [], pinned: [] });
  assert.equal(wkEl.hidden, false, label + ": bg reply must NOT hide #super-working while queued_chat=true");
  assert.equal(wkEl.textContent, "耳朵一动，收到了…", label + ": still holds received stage for unanswered queued U2");

  // B3: Active turn picks up U2, then answers U2 -> hides 0ms!
  T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "chat", replied: false, queued_chat: false }, entries: entriesBgReplied, workers: [], pending: [], pinned: [] });
  advanceMs(180);
  assert.ok(zhQuips.has(wkEl.textContent), label + ": U2 promoted to rotating thinking copy");
  const entriesU2Done = [...entriesBgReplied, { id: "e6", role: "calico", text: "内存占用正常。", at: new Date(fakeNow + 20).toISOString() }];
  T.applyLiveSuper({ router: { alive: true, status: "working", replied: true, queued_chat: false }, entries: entriesU2Done, workers: [], pending: [], pinned: [] });
  assert.equal(wkEl.hidden, true, label + ": hides in 0ms once U2 is answered and queued_chat=false");

  // ── Scenario C: Yellow blocked toast proactive dismissal (even while hovered/focused) ──
  toastsEl.replaceChildren();
  const priorFocusBtn = makeEl("prior-btn", "BUTTON");
  docActiveElement = priorFocusBtn;
  // Frames as the Hub sends them: its episodes (transition_id, "-" none open) and the dialogs it queues (todo).
  const askOn = (...panes) => panes.map((p) => ({ kind: "ask", pane_id: p }));
  T.notifyTransitions({
    agents: [
      { pane_id: "w8:p1", name: "deploy-wk", label: "部署检查", kind: "codex", status: "working", is_agent: true, transition_id: "-" },
      { pane_id: "w9:p1", name: "lint-wk", label: "静态检查", kind: "claude", status: "working", is_agent: true, transition_id: "-" },
    ],
    todo: [],
  });
  T.notifyTransitions({
    agents: [
      { pane_id: "w8:p1", name: "deploy-wk", label: "部署检查", kind: "codex", status: "blocked", ask_silenced: false, is_agent: true, transition: "blocked", transition_id: "b1" },
      { pane_id: "w9:p1", name: "lint-wk", label: "静态检查", kind: "claude", status: "blocked", ask_silenced: false, is_agent: true, transition: "blocked", transition_id: "b2" },
    ],
    todo: askOn("w8:p1", "w9:p1"),
  });
  T.toast("已保存配置");
  assert.equal(toastsEl.children.length, 3, label + ": 2 yellow blocked toasts + 1 normal toast mounted");
  const blkToastA = toastsEl.children.find((el) => el.dataset.paneId === "w8:p1");
  const blkToastB = toastsEl.children.find((el) => el.dataset.paneId === "w9:p1");
  assert.ok(blkToastA && blkToastA.dataset.toastTag === "blocked" && blkToastA.dataset.worker === "deploy-wk", label + ": blocked toast A tagged with pane/worker");
  assert.ok(blkToastB && blkToastB.dataset.toastTag === "blocked" && blkToastB.dataset.worker === "lint-wk", label + ": blocked toast B tagged with pane/worker");

  // Hover & focus blocked toast A (pausing its TTL timer!) -> resuming working MUST still dismiss it immediately!
  blkToastA.dispatch("mouseenter");
  const closeBtnA = blkToastA.querySelector(".toast-x");
  closeBtnA.focus();
  blkToastA.dispatch("focusin");
  T.notifyTransitions({
    agents: [
      { pane_id: "w8:p1", name: "deploy-wk", label: "部署检查", kind: "codex", status: "working", is_agent: true, transition_id: "-" },
      { pane_id: "w9:p1", name: "lint-wk", label: "静态检查", kind: "claude", status: "blocked", ask_silenced: false, is_agent: true, transition: "blocked", transition_id: "b2" },
    ],
    todo: askOn("w9:p1"),
  });
  assert.equal(toastsEl.children.some((el) => el.dataset.paneId === "w8:p1"), false, label + ": unblocked worker A immediately dismisses yellow toast despite hover/focus");
  assert.equal(toastsEl.children.some((el) => el.dataset.paneId === "w9:p1"), true, label + ": still-blocked worker B keeps its toast");
  assert.equal(toastsEl.children.some((el) => el.dataset.msg === "已保存配置"), true, label + ": unrelated normal toast stays intact");
  assert.equal(docActiveElement, blkToastB.querySelector(".toast-x"), label + ": dismissing focused toast moves focus to next remaining toast");

  // Disappearing/silenced worker B also dismisses its blocked toast immediately.
  T.notifyTransitions({
    agents: [
      { pane_id: "w8:p1", name: "deploy-wk", label: "部署检查", kind: "codex", status: "working", is_agent: true, transition_id: "-" },
    ],
    todo: [],
  });
  assert.equal(toastsEl.children.some((el) => el.dataset.paneId === "w9:p1"), false, label + ": vanished blocked pane immediately clears its yellow toast");

  // ── Scenario D: The approval bar, nav badge and title follow the Hub's to-do queue (state.todo) ──
  toastsEl.replaceChildren();
  T.setSup({ router: { alive: true, status: "idle" }, entries: entriesU2Done, workers: [], pending: [], pinned: [] });
  const pushAsk = (id) => ({ id: "ask:w10:p1", kind: "ask", pane_id: "w10:p1", name: "push-wk",
    ask: { id, question: "Allow git push?", choices: [{ text: "1", label: "Allow once", current: true, keys: ["1", "enter"] }] } });
  const hubSnap = (status, todo) => {
    T.setState({ ok: true, agents: [{ pane_id: "w10:p1", name: "push-wk", label: "推送验证", kind: "codex", status, ask_silenced: false, is_agent: true, cwd: "/repo" }], shells: [], machines: [], todo });
    T.renderPendingBar({ skipJump: true });
    T.syncNavPendingBadge();
  };

  // D1: herdr says blocked but the Hub queues no dialog -> nothing waits for the user.
  hubSnap("blocked", []);
  assert.equal(T.blockedAskPendingItems().length, 0, label + ": a blocked pane without a queued dialog has no pending ask");
  assert.equal(T.unifiedPendingCount(), 0, label + ": unifiedPendingCount stays 0 without a queued dialog");
  assert.equal(getEl("#pending-wrap").hidden, true, label + ": #pending-wrap hidden without a queued dialog");
  assert.equal(getEl("#nav-pending").hidden, true, label + ": #nav-pending hidden without a queued dialog");
  assert.equal(sandbox.document.title, "Calico", label + ": document.title has no (1) prefix without a queued dialog");

  // D2: The Hub queues a dialog on the same still-blocked pane -> it surfaces cleanly.
  hubSnap("blocked", [pushAsk("dlg-push")]);
  assert.equal(T.blockedAskPendingItems().length, 1, label + ": a queued dialog surfaces the approval item");
  assert.equal(T.unifiedPendingCount(), 1, label + ": unifiedPendingCount is 1 with a queued dialog");
  assert.equal(getEl("#pending-wrap").hidden, false, label + ": #pending-wrap visible with a queued dialog");
  assert.equal(getEl("#nav-pending").textContent, "1", label + ": #nav-pending counts the queued dialog");

  // D3: The live stream sees the pane working first -> its toast goes now; the Hub's next snapshot retracts the item.
  T.toast("推送验证 需要你确认", "attn", { key: "blocked:w10:p1", tag: "blocked", paneId: "w10:p1", worker: "push-wk" });
  T.syncSuperAskFromLive("w10:p1", "push-wk", { status: "working", tail: "Running git push..." });
  assert.equal(toastsEl.children.some((el) => el.dataset.paneId === "w10:p1"), false, label + ": live stream working dismisses blocked toast");
  hubSnap("working", []);
  assert.equal(T.blockedAskPendingItems().length, 0, label + ": the Hub's empty queue retracts the approval item");
  assert.equal(getEl("#pending-wrap").hidden, true, label + ": #pending-wrap hides once the pane works again");
  assert.equal(getEl("#nav-pending").hidden, true, label + ": #nav-pending hides once the pane works again");

  // D4: blocked -> working -> blocked again with a new dialog shows it again.
  hubSnap("blocked", [pushAsk("dlg-push-2")]);
  assert.equal(T.blockedAskPendingItems().length, 1, label + ": fresh blocked transition after unblock shows approval item again");
  assert.equal(getEl("#nav-pending").textContent, "1", label + ": #nav-pending counts the new dialog");

  // ── Scenario E: No trailing-user inference on empty/unknown turn_kind + neutral background header copy ──
  const entriesTrailingUser = [
    ...entriesU2Done,
    { id: "e200", role: "user", text: "历史上未回复的最后一条消息", at: new Date(fakeNow + 100).toISOString() },
  ];
  T.setSup({ router: { alive: true, status: "idle" }, entries: entriesTrailingUser, workers: [], pending: [], pinned: [] });
  T.renderSuper({ immediate: true });
  assert.equal(wkEl.hidden, true, label + ": idle with trailing user starts hidden");

  // E1: working + empty/unknown turn_kind with trailing user MUST NEVER light up #super-working!
  T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "", queued_chat: false }, entries: entriesTrailingUser, workers: [], pending: [], pinned: [] });
  advanceMs(250);
  assert.equal(wkEl.hidden, true, label + ": empty turn_kind + trailing user must NOT light up #super-working");

  T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "mystery", queued_chat: false }, entries: entriesTrailingUser, workers: [], pending: [], pinned: [] });
  advanceMs(250);
  assert.equal(wkEl.hidden, true, label + ": unknown turn_kind + trailing user must NOT light up #super-working");

  T.applyLiveSuper({ router: { alive: false, status: "starting", turn_kind: "", queued_chat: false }, entries: entriesTrailingUser, workers: [], pending: [], pinned: [] });
  advanceMs(250);
  assert.equal(wkEl.hidden, true, label + ": starting with unknown turn_kind and no queued_chat/local send stays silent");

  // E2: Already-mounted working bubble tolerates brief unknown turn_kind up to 350ms, then hides; explicit background hides at 0ms!
  T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "chat", queued_chat: false }, entries: entriesTrailingUser, workers: [], pending: [], pinned: [] });
  advanceMs(180);
  assert.equal(wkEl.hidden, false, label + ": real working+chat mounts #super-working");
  T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "", queued_chat: false }, entries: entriesTrailingUser, workers: [], pending: [], pinned: [] });
  advanceMs(200);
  assert.equal(wkEl.hidden, false, label + ": already-mounted working bubble holds during 350ms anti-flicker on unknown turn_kind");
  advanceMs(160);
  assert.equal(wkEl.hidden, true, label + ": already-mounted working bubble hides once 350ms anti-flicker expires");

  T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "chat", queued_chat: false }, entries: entriesTrailingUser, workers: [], pending: [], pinned: [] });
  advanceMs(180);
  assert.equal(wkEl.hidden, false, label + ": remounted working+chat before explicit background check");
  T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "background", queued_chat: false }, entries: entriesTrailingUser, workers: [], pending: [], pinned: [] });
  assert.equal(wkEl.hidden, true, label + ": explicit background with no human waiting hides #super-working immediately (0ms)");

  // E3: Pure background turn shows neutral copy in header & sidebar in both ZH and EN while bottom-left stays silent.
  sandbox.CalicoI18n.setLang("zh");
  assert.equal(T.chpHeadState({ alive: true, status: "working", turn_kind: "background" }).human, "后台处理中", label + ": ZH header working+background uses neutral label");
  assert.equal(T.chpHeadState({ alive: true, status: "waiting", turn_kind: "background" }).human, "后台处理中", label + ": ZH header waiting+background uses neutral label");
  assert.equal(T.chpHeadState({ alive: false, status: "starting", turn_kind: "background" }).human, "后台处理中", label + ": ZH header starting+background uses neutral label");
  assert.equal(T.chpHeadState({ alive: true, status: "working", turn_kind: "chat" }).human, "在想…", label + ": ZH header working+chat keeps 在想…");
  T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "background", queued_chat: false }, entries: entriesTrailingUser, workers: [], pending: [], pinned: [] });
  T.renderSide();
  assert.equal(wkEl.hidden, true, label + ": ZH pure background keeps #super-working silent");
  assert.ok(getEl("#router-status").textContent.includes("后台处理中"), label + ": ZH #router-status shows neutral background label");
  assert.ok(getEl("#nav-calico-sub").textContent.includes("后台处理中"), label + ": ZH #nav-calico-sub shows neutral background label");

  sandbox.CalicoI18n.setLang("en");
  assert.equal(T.chpHeadState({ alive: true, status: "working", turn_kind: "background" }).human, "Background", label + ": EN header working+background uses neutral label");
  assert.equal(T.chpHeadState({ alive: true, status: "working", turn_kind: "chat" }).human, "Thinking…", label + ": EN header working+chat keeps Thinking…");
  T.renderSuper({ immediate: true });
  T.renderSide();
  assert.ok(getEl("#router-status").textContent.includes("Background"), label + ": EN #router-status shows neutral background label");
  assert.ok(getEl("#nav-calico-sub").textContent.includes("Background"), label + ": EN #nav-calico-sub shows neutral background label");
  sandbox.CalicoI18n.setLang("zh");

  // E4: Pure background stays silent even with slow/stuck health; Feishu-forwarded human chat (Via/source_label) preserves bottom #super-working!
  T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "background", health: "slow", queued_chat: false }, entries: entriesTrailingUser, workers: [], pending: [], pinned: [] });
  advanceMs(250);
  assert.equal(wkEl.hidden, true, label + ": pure background + health=slow keeps #super-working hidden");
  T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "background", health: "stuck", queued_chat: false }, entries: entriesTrailingUser, workers: [], pending: [], pinned: [] });
  advanceMs(250);
  assert.equal(wkEl.hidden, true, label + ": pure background + health=stuck keeps #super-working hidden");

  const entriesFeishuVia = [
    ...entriesTrailingUser,
    { id: "e205", role: "user", text: "飞书转发来的消息，帮我查下状态", channel: "feishu", source_label: "Via Feishu", at: new Date(fakeNow + 150).toISOString() },
  ];
  T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "chat", queued_chat: false }, entries: entriesFeishuVia, workers: [], pending: [], pinned: [] });
  advanceMs(180);
  assert.equal(wkEl.hidden, false, label + ": Feishu-forwarded human chat (with Via source_label) keeps normal #super-working thinking row");
  T.applyLiveSuper({ router: { alive: true, status: "idle", queued_chat: false }, entries: entriesFeishuVia, workers: [], pending: [], pinned: [] });
  advanceMs(400);
  assert.equal(wkEl.hidden, true, label + ": Feishu-forwarded turn hides cleanly when idle");

  // ── Scenario F: Option click (pick: true) mounts #super-working on the same frame with CSS data-enter-delay="pick" (zero 50px bounce); consecutive rapid sends keep 0ms continuous handoff ──
  const optEntry = { id: "e210", role: "calico", text: "请选择方案：", options: ["方案 A", "方案 B"], at: new Date(fakeNow + 200).toISOString() };
  const entriesWithOpt = [...entriesTrailingUser, optEntry];
  T.setSup({ router: { alive: true, status: "idle" }, entries: entriesWithOpt, workers: [], pending: [], pinned: [] });
  T.renderSuper({ immediate: true });
  assert.equal(wkEl.hidden, true, label + ": idle option card starts with #super-working hidden");

  let resolvePick;
  sayDeferred = {
    promise: new Promise((res) => {
      resolvePick = () => res({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ entry: "e210", trigger: "t210" }), text: async () => '{"entry":"e210","trigger":"t210"}' });
    }),
  };
  const pickP = T.sendSuper("方案 A", { entry: "e210", who: "Calico", text: "请选择方案：" }, false, "cid-pick-1", { pick: true });
  assert.equal(wkEl.hidden, false, label + ": option click mounts #super-working on the same frame to reserve layout height without secondary bounce");
  assert.equal(wkEl.textContent, "耳朵一动，收到了…", label + ": option click shows received copy immediately in layout");
  assert.equal(wkEl.dataset.entering, "1", label + ": option click arms entrance attribute on #super-working");
  assert.equal(wkEl.dataset.enterDelay, "pick", label + ": option click marks data-enter-delay=pick for 140ms CSS visual stagger");
  assert.ok(activeTimers(680).length >= 1, label + ": option click arms 680ms (140ms delay + 540ms enter) cleanup timer");
  resolvePick();
  await pickP;
  // Intermediate SSE before queued_chat flips true still has e210 in entries -> isPick guard must NOT drop #super-working or strip enterDelay early!
  T.applyLiveSuper({ router: { alive: true, status: "idle", queued_chat: false }, entries: entriesWithOpt, workers: [], pending: [], pinned: [] });
  assert.equal(wkEl.hidden, false, label + ": option click survives intermediate SSE referencing existing option entry");
  assert.equal(wkEl.dataset.enterDelay, "pick", label + ": intermediate SSE preserves data-enter-delay=pick during CSS fade-in window");
  T.applyLiveSuper({ router: { alive: true, status: "idle", queued_chat: true }, entries: entriesWithOpt, workers: [], pending: [], pinned: [] });
  assert.equal(wkEl.hidden, false, label + ": option click hands off seamlessly to server queued_chat");
  assert.equal(wkEl.dataset.enterDelay, "pick", label + ": queued_chat SSE preserves in-flight data-enter-delay=pick");
  advanceMs(680);
  assert.equal(wkEl.dataset.entering, undefined, label + ": 680ms enter timer strips data-entering");
  assert.equal(wkEl.dataset.enterDelay, undefined, label + ": 680ms enter timer strips data-enter-delay");
  T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "chat", queued_chat: false }, entries: entriesWithOpt, workers: [], pending: [], pinned: [] });
  advanceMs(180);
  assert.ok(zhQuips.has(wkEl.textContent), label + ": option click promotes to playful thinking copy");
  const entriesAfterPick = [...entriesWithOpt, { id: "e211", role: "calico", text: "好的，执行方案 A。", at: new Date(fakeNow + 300).toISOString() }];
  T.applyLiveSuper({ router: { alive: true, status: "working", replied: true, queued_chat: false }, entries: entriesAfterPick, workers: [], pending: [], pinned: [] });
  assert.equal(wkEl.hidden, true, label + ": option click hides immediately on Calico reply");
  assert.equal(wkEl.dataset.enterDelay, undefined, label + ": hiding clears data-enter-delay");

  // Fast SSE queued_chat=true arriving during CSS pick delay keeps #super-working mounted steadily and clears delay cleanly on reply.
  const optEntry2 = { id: "e212", role: "calico", text: "第二个确认：", options: ["继续", "暂停"], at: new Date(fakeNow + 320).toISOString() };
  const entriesWithOpt2 = [...entriesAfterPick, optEntry2];
  T.setSup({ router: { alive: true, status: "idle" }, entries: entriesWithOpt2, workers: [], pending: [], pinned: [] });
  T.renderSuper({ immediate: true });
  await T.sendSuper("继续", { entry: "e212", who: "Calico", text: "第二个确认：" }, false, "cid-pick-2", { pick: true });
  assert.equal(wkEl.hidden, false, label + ": second option click mounts #super-working on same frame");
  assert.equal(wkEl.dataset.enterDelay, "pick", label + ": second option click marks data-enter-delay=pick");
  advanceMs(40);
  T.applyLiveSuper({ router: { alive: true, status: "idle", queued_chat: true }, entries: entriesWithOpt2, workers: [], pending: [], pinned: [] });
  assert.equal(wkEl.hidden, false, label + ": early queued_chat SSE keeps #super-working steadily mounted");
  assert.equal(wkEl.textContent, "耳朵一动，收到了…", label + ": same-frame handoff keeps received copy");
  assert.equal(wkEl.dataset.enterDelay, "pick", label + ": early queued_chat SSE keeps CSS visual stagger intact");
  const entriesAfterPick2 = [...entriesWithOpt2, { id: "e213", role: "calico", text: "收到，继续推进。", at: new Date(fakeNow + 520).toISOString() }];
  T.applyLiveSuper({ router: { alive: true, status: "idle", queued_chat: false }, entries: entriesAfterPick2, workers: [], pending: [], pinned: [] });
  assert.equal(wkEl.hidden, true, label + ": hides cleanly on second pick reply");
  assert.equal(wkEl.dataset.enterDelay, undefined, label + ": second pick reply clears data-enter-delay immediately");

  // Consecutive rapid sends (U1 + U2 while idle) keep 0ms continuity across first POST ack and SSE.
  T.setSup({ router: { alive: true, status: "idle" }, entries: entriesAfterPick, workers: [], pending: [], pinned: [] });
  T.renderSuper({ immediate: true });
  let resolveRapid1, resolveRapid2;
  sayDeferred = {
    promise: new Promise((res) => {
      resolveRapid1 = () => res({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ entry: "e220", trigger: "t220" }), text: async () => '{"entry":"e220","trigger":"t220"}' });
    }),
  };
  const rapidP1 = T.sendSuper("第一条连发", null, false, "cid-rapid-1");
  assert.equal(wkEl.hidden, false, label + ": rapid send #1 mounts at 0ms");
  assert.equal(wkEl.textContent, "耳朵一动，收到了…", label + ": rapid send #1 shows received copy");
  sayDeferred = {
    promise: new Promise((res) => {
      resolveRapid2 = () => res({ ok: true, status: 200, headers: { get: () => "application/json" }, json: async () => ({ entry: "e221", trigger: "t221" }), text: async () => '{"entry":"e221","trigger":"t221"}' });
    }),
  };
  const rapidP2 = T.sendSuper("第二条连发", null, false, "cid-rapid-2");
  assert.equal(wkEl.hidden, false, label + ": rapid send #2 keeps #super-working steady at 0ms");
  resolveRapid1();
  await rapidP1;
  const entriesAfterRapid1 = [...entriesAfterPick, { id: "e220", role: "user", text: "第一条连发", client_msg_id: "cid-rapid-1", at: new Date(fakeNow + 400).toISOString() }];
  T.applyLiveSuper({ router: { alive: true, status: "idle", queued_chat: false }, entries: entriesAfterRapid1, workers: [], pending: [], pinned: [] });
  assert.equal(wkEl.hidden, false, label + ": rapid send #2 keeps #super-working visible while #1 SSE lands");
  resolveRapid2();
  await rapidP2;
  const entriesAfterRapid2 = [...entriesAfterRapid1, { id: "e221", role: "user", text: "第二条连发", client_msg_id: "cid-rapid-2", at: new Date(fakeNow + 410).toISOString() }];
  T.applyLiveSuper({ router: { alive: true, status: "idle", queued_chat: true }, entries: entriesAfterRapid2, workers: [], pending: [], pinned: [] });
  assert.equal(wkEl.hidden, false, label + ": rapid send batch seamlessly bridged by queued_chat");
  T.applyLiveSuper({ router: { alive: true, status: "working", turn_kind: "chat", queued_chat: false }, entries: entriesAfterRapid2, workers: [], pending: [], pinned: [] });
  advanceMs(180);
  assert.ok(zhQuips.has(wkEl.textContent), label + ": rapid send batch promotes to rotating thinking quips");
  const entriesRapidDone = [...entriesAfterRapid2, { id: "e222", role: "calico", text: "两条都已处理完成。", at: new Date(fakeNow + 500).toISOString() }];
  T.applyLiveSuper({ router: { alive: true, status: "working", replied: true, queued_chat: false }, entries: entriesRapidDone, workers: [], pending: [], pinned: [] });
  assert.equal(wkEl.hidden, true, label + ": rapid send batch hides immediately on reply");
}

(async () => {
  await runSuite("web/app.js", webAppSrc);
  console.log("ALL THINKING TIMING & CONFIRM CLEAR JS TESTS PASSED");
})().catch((err) => { console.error(err); process.exit(1); });
`
	out, err := runNodeTest(t, filepath.Join("..", ".."), script)
	if err != nil {
		t.Fatalf("thinking timing & confirm clear JS test failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "ALL THINKING TIMING & CONFIRM CLEAR JS TESTS PASSED") {
		t.Fatalf("JS test exited without completion marker:\n%s", string(out))
	}
	t.Logf("%s", string(out))
}
