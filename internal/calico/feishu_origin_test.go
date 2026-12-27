package calico

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	larkcallback "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

func makeFeishuTopicMsg(eventID, msgID, chatID, chatType, rootID, threadID, openID, text string, withMention bool) *larkim.P2MessageReceiveV1 {
	body, _ := json.Marshal(map[string]string{"text": text})
	msg := &larkim.EventMessage{
		MessageId:   strPtr(msgID),
		ChatId:      strPtr(chatID),
		ChatType:    strPtr(chatType),
		MessageType: strPtr("text"),
		Content:     strPtr(string(body)),
	}
	if rootID != "" {
		msg.RootId = strPtr(rootID)
	}
	if threadID != "" {
		msg.ThreadId = strPtr(threadID)
	}
	if withMention {
		msg.Mentions = []*larkim.MentionEvent{{
			Key:           strPtr("@_user_1"),
			Id:            &larkim.UserId{OpenId: strPtr("ou_bot_calico")},
			MentionedType: strPtr("bot"),
			Name:          strPtr("Calico Test Bot"),
		}}
	}
	return &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: eventID}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr(openID)},
			},
			Message: msg,
		},
	}
}

func spawnSyntheticWorker(sp *Super, name, thread, by, explicitOrigin, resume string) *Worker {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	if thread == "" {
		thread = mainThread
	}
	originEntry := sp.resolveSpawnOriginLocked(thread, name, by, resume, explicitOrigin)
	w := &Worker{
		Name:        name,
		Kind:        "claude",
		Cwd:         sp.dir,
		Task:        "task for " + name,
		Thread:      thread,
		CreatedBy:   by,
		CreatedAt:   time.Now(),
		Status:      "working",
		OriginEntry: originEntry,
		Session:     resume,
	}
	sp.st.Workers[name] = w
	sp.changedLocked()
	return w
}

func TestFeishuConcurrentTopicsWorkerReportAnchorsWithoutCrossTalk(t *testing.T) {
	t.Parallel()
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	ctx := context.Background()
	cfg := FeishuConfig{
		AppID:            "cli_test_app",
		AllowOpenIDs:     []string{"ou_allowed_owner"},
		GroupMentionOnly: true,
		InstantChatSync:  true,
	}

	// Owner also has a prior P2P chat so fallback would otherwise land in P2P.
	if err := fa.handleMessageReceive(ctx, makeFeishuTopicMsg(
		"evt_p2p_seed", "om_p2p_seed", "oc_p2p_owner", "p2p", "", "", "ou_allowed_owner", "先私聊打个招呼", false,
	), sink); err != nil {
		t.Fatalf("p2p seed: %v", err)
	}

	// Topic A arrives in a Feishu topic group.
	if err := fa.handleMessageReceive(ctx, makeFeishuTopicMsg(
		"evt_topic_a", "om_topic_a1", "oc_topic_grp", "group", "om_topic_a_root", "omt_topic_a", "ou_allowed_owner", "@_user_1 帮我跑一下任务 A", true,
	), sink); err != nil {
		t.Fatalf("topic A inbound: %v", err)
	}
	sp.mu.Lock()
	entryA := sp.st.Entries[len(sp.st.Entries)-1]
	trigA := sp.st.Triggers[len(sp.st.Triggers)-1]
	// Simulate Router receiving Topic A in its active turn.
	trigA.Status = "delivered"
	sp.routerTurnTriggers = []string{trigA.ID}
	sp.mu.Unlock()

	// Topic B arrives immediately as a queued trigger BEFORE Router spawns worker-a.
	// Auto-capture MUST bind worker-a to Topic A (the active delivered turn), NOT queued Topic B.
	if err := fa.handleMessageReceive(ctx, makeFeishuTopicMsg(
		"evt_topic_b", "om_topic_b1", "oc_topic_grp", "group", "om_topic_b_root", "omt_topic_b", "ou_allowed_owner", "@_user_1 同时跑一下任务 B", true,
	), sink); err != nil {
		t.Fatalf("topic B inbound: %v", err)
	}
	sp.mu.Lock()
	entryB := sp.st.Entries[len(sp.st.Entries)-1]
	trigB := sp.st.Triggers[len(sp.st.Triggers)-1]
	sp.mu.Unlock()

	workerA := spawnSyntheticWorker(sp, "worker-a", mainThread, routerName, "", "")
	if workerA.OriginEntry != entryA.ID {
		t.Fatalf("worker-a OriginEntry = %q, want %q (must not steal queued Topic B %q)", workerA.OriginEntry, entryA.ID, entryB.ID)
	}

	// Now Router finishes turn A and receives Topic B in the next turn, then spawns worker-b.
	sp.mu.Lock()
	trigB.Status = "delivered"
	sp.routerTurnTriggers = []string{trigB.ID}
	sp.mu.Unlock()
	workerB := spawnSyntheticWorker(sp, "worker-b", mainThread, routerName, "", "")
	if workerB.OriginEntry != entryB.ID {
		t.Fatalf("worker-b OriginEntry = %q, want %q", workerB.OriginEntry, entryB.ID)
	}

	// Age lastInbound past the 15-minute instant sync window to verify worker report
	// routing relies on persisted origin tracing rather than recency.
	fa.mu.Lock()
	fa.lastInbound.at = time.Now().Add(-2 * feishuInstantSyncWindow)
	fa.mu.Unlock()

	// Worker A finishes while lastInbound is Topic B.
	if err := sp.Report("worker-a", "任务 A 全部检查通过，产出已就绪"); err != nil {
		t.Fatalf("Report(worker-a): %v", err)
	}
	sp.mu.Lock()
	reportTrigA := sp.st.Triggers[len(sp.st.Triggers)-1]
	reportEntryA := sp.st.Entries[len(sp.st.Entries)-1]
	sp.mu.Unlock()

	replyA, _ := sp.Reply(mainThread, "任务 A 已完成，结果已整理好。", reportTrigA.ID, nil, false)
	// Web UI quote dereferences hidden worker report trigger to human origin entryA while keeping Worker provenance.
	if replyA.Re == nil || replyA.Re.Entry != entryA.ID || replyA.Re.Who != "你" || replyA.Re.Worker != "worker-a" || reportEntryA == nil {
		t.Fatalf("Web UI quote broken on worker report reply: %+v (want Entry=%s Who=你 Worker=worker-a)", replyA.Re, entryA.ID)
	}
	if !fa.ShouldInstantSync(replyA, false) {
		t.Fatal("ShouldInstantSync(replyA) must be true via worker-a OriginEntry even when lastInbound is Topic B and stale")
	}
	targetA := fa.resolveDeliveryTarget(replyA, cfg)
	if targetA.recvType != "chat_id" || targetA.recvID != "oc_topic_grp" || targetA.replyMsgID != "om_topic_a1" || !targetA.replyInThread {
		t.Fatalf("resolveDeliveryTarget(replyA) = %+v, want chat_id/oc_topic_grp/om_topic_a1 replyInThread=true", targetA)
	}
	callA := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost &&
			c.Path == "/open-apis/im/v1/messages/om_topic_a1/reply" &&
			strings.Contains(extractCardContent(c.Body), "任务 A 已完成")
	})
	var bodyA struct {
		ReplyInThread bool `json:"reply_in_thread"`
	}
	if err := json.Unmarshal([]byte(callA.Body), &bodyA); err != nil || !bodyA.ReplyInThread {
		t.Fatalf("Topic A worker reply must set reply_in_thread=true, got body=%s", callA.Body)
	}

	// Verify Task A reply NEVER landed in Topic B or P2P.
	ff.mu.Lock()
	for _, c := range ff.calls {
		if strings.Contains(extractCardContent(c.Body), "任务 A 已完成") && c.Path != "/open-apis/im/v1/messages/om_topic_a1/reply" {
			ff.mu.Unlock()
			t.Fatalf("Task A reply leaked to wrong Feishu destination: %+v", c)
		}
	}
	ff.mu.Unlock()

	// Now Worker B finishes and routes cleanly to Topic B without touching Topic A.
	if err := sp.Report("worker-b", "任务 B 修复完成"); err != nil {
		t.Fatalf("Report(worker-b): %v", err)
	}
	sp.mu.Lock()
	reportTrigB := sp.st.Triggers[len(sp.st.Triggers)-1]
	sp.mu.Unlock()
	replyB, _ := sp.Reply(mainThread, "任务 B 已完成。", reportTrigB.ID, nil, false)
	if replyB.Re == nil || replyB.Re.Worker != "worker-b" {
		t.Fatalf("replyB quote mismatch: %+v", replyB.Re)
	}
	callB := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost &&
			c.Path == "/open-apis/im/v1/messages/om_topic_b1/reply" &&
			strings.Contains(extractCardContent(c.Body), "任务 B 已完成。")
	})
	var bodyB struct {
		ReplyInThread bool `json:"reply_in_thread"`
	}
	if err := json.Unmarshal([]byte(callB.Body), &bodyB); err != nil || !bodyB.ReplyInThread {
		t.Fatalf("Topic B worker reply must set reply_in_thread=true, got body=%s", callB.Body)
	}

	// Follow-up worker spawned during worker-a's report turn inherits Topic A automatically.
	sp.mu.Lock()
	reportTrigA.Status = "delivered"
	sp.routerTurnTriggers = []string{reportTrigA.ID}
	sp.mu.Unlock()
	workerA2 := spawnSyntheticWorker(sp, "worker-a2", mainThread, routerName, "", "")
	if workerA2.OriginEntry != entryA.ID {
		t.Fatalf("follow-up worker-a2 OriginEntry = %q, want %q", workerA2.OriginEntry, entryA.ID)
	}
	if err := sp.Report("worker-a2", "二次验证通过"); err != nil {
		t.Fatalf("Report(worker-a2): %v", err)
	}
	sp.mu.Lock()
	reportTrigA2 := sp.st.Triggers[len(sp.st.Triggers)-1]
	sp.mu.Unlock()
	_, _ = sp.Reply(mainThread, "任务 A 二次验证也已通过。", reportTrigA2.ID, nil, false)
	ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost &&
			c.Path == "/open-apis/im/v1/messages/om_topic_a1/reply" &&
			strings.Contains(extractCardContent(c.Body), "任务 A 二次验证也已通过。")
	})

	// Explicit --origin (both CLI flag parsing and trigger/entry resolution) pins Topic A
	// even when Topic B is the active Router turn.
	sp.mu.Lock()
	sp.routerTurnTriggers = []string{trigB.ID}
	sp.mu.Unlock()
	parsed, err := parseSpawn([]string{"--name", "explicit-a", "--origin", "#" + trigA.ID, "explicit task"}, nil, true)
	if err != nil {
		t.Fatalf("parseSpawn --origin: %v", err)
	}
	if parsed["origin"] != "#"+trigA.ID {
		t.Fatalf("parseSpawn origin = %v, want %q", parsed["origin"], "#"+trigA.ID)
	}
	workerExplicit := spawnSyntheticWorker(sp, "explicit-a", mainThread, routerName, "#"+trigA.ID, "")
	if workerExplicit.OriginEntry != entryA.ID {
		t.Fatalf("explicit --origin worker OriginEntry = %q, want %q", workerExplicit.OriginEntry, entryA.ID)
	}
	if show, ok := sp.Show("explicit-a"); !ok || !strings.Contains(show, "origin: "+entryA.ID) {
		t.Fatalf("Show(explicit-a) missing origin line: ok=%v\n%s", ok, show)
	}

	// Ambiguous multi-topic Router turn ([trigA, trigB] in the same batch):
	// auto-capture MUST refuse to guess (OriginEntry == "") so the report safely
	// falls back to the main P2P window instead of cross-posting into Topic B,
	// while explicit --origin / --re still lets the model pin Topic A deterministically.
	sp.mu.Lock()
	sp.routerTurnTriggers = []string{trigA.ID, trigB.ID}
	sp.mu.Unlock()
	workerAmbig := spawnSyntheticWorker(sp, "worker-ambig", mainThread, routerName, "", "")
	if workerAmbig.OriginEntry != "" {
		t.Fatalf("ambiguous multi-topic turn must not guess OriginEntry, got %q", workerAmbig.OriginEntry)
	}
	if err := sp.Report("worker-ambig", "多话题批处理下未显式指定归属的任务完成"); err != nil {
		t.Fatalf("Report(worker-ambig): %v", err)
	}
	sp.mu.Lock()
	ambigTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
	sp.mu.Unlock()
	ambigReply, _ := sp.Reply(mainThread, "无显式锚点的回报安全回主窗口。", ambigTrig.ID, nil, false)
	if rt, rid, rmsg := fa.targetForEntry(ambigReply, cfg); rt != "chat_id" || rid != "oc_p2p_owner" || rmsg != "" {
		t.Fatalf("ambiguous worker reply must fall back to P2P main chat, got (%q,%q,%q)", rt, rid, rmsg)
	}
	// Model explicitly quoting #tA via --re still routes deterministically to Topic A.
	explicitReReply, _ := sp.Reply(mainThread, "模型显式 --re 指定回话题 A。", trigA.ID, nil, false)
	targetExplicitRe := fa.resolveDeliveryTarget(explicitReReply, cfg)
	if targetExplicitRe.recvType != "chat_id" || targetExplicitRe.recvID != "oc_topic_grp" || targetExplicitRe.replyMsgID != "om_topic_a1" || !targetExplicitRe.replyInThread {
		t.Fatalf("explicit --re #tA routing = %+v, want Topic A", targetExplicitRe)
	}
}

func TestFeishuSilentOptPickSpawnsWorkerReturningToSameTopic(t *testing.T) {
	t.Parallel()
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	ctx := context.Background()

	// Topic A asks a question in a topic group; Calico replies with --opt buttons in Topic A.
	if err := fa.handleMessageReceive(ctx, makeFeishuTopicMsg(
		"evt_opt_a", "om_opt_a1", "oc_topic_opt", "group", "", "omt_opt_a", "ou_allowed_owner", "@_user_1 怎么修这个串话题 bug？", true,
	), sink); err != nil {
		t.Fatalf("topic A inbound: %v", err)
	}
	sp.mu.Lock()
	entryA := sp.st.Entries[len(sp.st.Entries)-1]
	sp.mu.Unlock()

	optCard, _ := sp.Reply(mainThread, "定位到根因了，是否直接开修并灰度？", entryA.ID, []string{"直接开修并灰度", "先看方案"}, false)
	ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages/om_opt_a1/reply"
	})

	// Topic B arrives in the same group under a different topic BEFORE owner clicks the card in Topic A.
	if err := fa.handleMessageReceive(ctx, makeFeishuTopicMsg(
		"evt_opt_b", "om_opt_b1", "oc_topic_opt", "group", "", "omt_opt_b", "ou_allowed_owner", "@_user_1 顺便查下另一个问题", true,
	), sink); err != nil {
		t.Fatalf("topic B inbound: %v", err)
	}

	// Owner clicks option 0 on Topic A's card (silent pick: zero user bubble added!).
	if _, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_opt_a_click"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
			Context:  &larkcallback.Context{OpenChatID: "oc_topic_opt", OpenMessageID: "om_opt_card_a"},
			Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "pick_opt", "entry_id": optCard.ID, "opt_idx": "0"}},
		},
	}, sink); err != nil {
		t.Fatalf("handleCardAction pick_opt: %v", err)
	}
	sp.mu.Lock()
	pickTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
	pickTrig.Status = "delivered"
	sp.routerTurnTriggers = []string{pickTrig.ID}
	sp.mu.Unlock()

	// Router spawns worker from the silent pick trigger (no user bubble exists for the click).
	workerFix := spawnSyntheticWorker(sp, "fix-thread-cross", mainThread, routerName, "", "")
	if workerFix.OriginEntry != optCard.ID {
		t.Fatalf("worker OriginEntry = %q, want picked card %q", workerFix.OriginEntry, optCard.ID)
	}

	// Another message arrives in Topic B before worker finishes.
	if err := fa.handleMessageReceive(ctx, makeFeishuTopicMsg(
		"evt_opt_b2", "om_opt_b2", "oc_topic_opt", "group", "om_opt_b1", "omt_opt_b", "ou_allowed_owner", "@_user_1 B 话题补充一下", true,
	), sink); err != nil {
		t.Fatalf("topic B follow-up: %v", err)
	}

	if err := sp.Report("fix-thread-cross", "修复完成并单测全绿"); err != nil {
		t.Fatalf("Report: %v", err)
	}
	sp.mu.Lock()
	reportTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
	sp.mu.Unlock()

	_, _ = sp.Reply(mainThread, "串话题缺陷已修完并灰度上线。", reportTrig.ID, nil, false)
	call := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost &&
			c.Path == "/open-apis/im/v1/messages/om_opt_card_a/reply" &&
			strings.Contains(extractCardContent(c.Body), "串话题缺陷已修完并灰度上线。")
	})
	var payload struct {
		ReplyInThread bool `json:"reply_in_thread"`
	}
	if err := json.Unmarshal([]byte(call.Body), &payload); err != nil || !payload.ReplyInThread {
		t.Fatalf("silent-pick worker reply must inherit thread mode (reply_in_thread=true), got body=%s", call.Body)
	}
}

func TestFeishuRestartRehydrateAndLRUBoundPersistence(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ff := newFakeFeishuServer(t)
	ctx := context.Background()

	newInstance := func() (*Super, *FeishuAdapter, EventSink) {
		s := &Server{token: "tok-restart-test", home: dir}
		sp, err := newSuper(s, dir)
		if err != nil {
			t.Fatalf("newSuper: %v", err)
		}
		s.sup = sp
		sp.Seen("http://127.0.0.1:7788")

		fa := sp.feishu
		fa.baseURLOverride = ff.srv.URL
		fa.httpClient = ff.srv.Client()

		cfgJSON, _ := json.Marshal(FeishuConfig{
			Region:           "cn",
			AppID:            "cli_restart_app",
			AllowOpenIDs:     []string{"ou_allowed_owner"},
			GroupMentionOnly: true,
			InstantChatSync:  true,
		})
		_ = sp.secrets.Update(feishuKind, map[string]string{
			"app_id":     "cli_restart_app",
			"app_secret": "sec_valid_feishu_test",
		})
		rec := IntegrationRecord{Kind: feishuKind, Enabled: true, Config: cfgJSON}
		_ = saveIntegration(sp.db, rec)
		sp.integrations.mu.Lock()
		sp.integrations.records[feishuKind] = rec
		sp.integrations.mu.Unlock()

		client := fa.newSDKClient("cli_restart_app", "sec_valid_feishu_test", "cn")
		sink := &managerSink{mgr: sp.integrations, kind: feishuKind}
		fa.mu.Lock()
		fa.activeCfg = parseFeishuConfig(cfgJSON)
		fa.activeSecret = "sec_valid_feishu_test"
		fa.activeClient = client
		fa.activeSink = sink
		fa.botOpenID = "ou_bot_calico"
		fa.botName = "Calico Test Bot"
		fa.mu.Unlock()
		return sp, fa, sink
	}

	// Boot 1: receive P2P + Topic A + Topic B, spawn workers, flush, and shut down Hub.
	sp1, fa1, sink1 := newInstance()
	if err := fa1.handleMessageReceive(ctx, makeFeishuTopicMsg(
		"evt_r_p2p", "om_r_p2p", "oc_r_p2p", "p2p", "", "", "ou_allowed_owner", "私聊起点", false,
	), sink1); err != nil {
		t.Fatalf("p2p inbound: %v", err)
	}
	if err := fa1.handleMessageReceive(ctx, makeFeishuTopicMsg(
		"evt_r_a", "om_r_a1", "oc_r_topic_grp", "group", "om_r_root_a", "omt_r_a", "ou_allowed_owner", "@_user_1 重启前派任务 A", true,
	), sink1); err != nil {
		t.Fatalf("topic A inbound: %v", err)
	}
	sp1.mu.Lock()
	entryA := sp1.st.Entries[len(sp1.st.Entries)-1]
	trigA := sp1.st.Triggers[len(sp1.st.Triggers)-1]
	trigA.Status = "delivered"
	sp1.routerTurnTriggers = []string{trigA.ID}
	sp1.mu.Unlock()
	spawnSyntheticWorker(sp1, "worker-restart-a", mainThread, routerName, "", "")

	if err := fa1.handleMessageReceive(ctx, makeFeishuTopicMsg(
		"evt_r_b", "om_r_b1", "oc_r_topic_grp", "group", "om_r_root_b", "omt_r_b", "ou_allowed_owner", "@_user_1 重启前派任务 B", true,
	), sink1); err != nil {
		t.Fatalf("topic B inbound: %v", err)
	}
	sp1.mu.Lock()
	trigB := sp1.st.Triggers[len(sp1.st.Triggers)-1]
	trigB.Status = "delivered"
	sp1.routerTurnTriggers = []string{trigB.ID}
	sp1.mu.Unlock()
	spawnSyntheticWorker(sp1, "worker-restart-b", mainThread, routerName, "", "")

	sp1.flush()
	if err := sp1.db.Close(); err != nil {
		t.Fatalf("close boot 1 db: %v", err)
	}

	// Boot 2: reopen the same herd.db — origins and worker OriginEntry MUST rehydrate automatically.
	sp2, fa2, _ := newInstance()
	t.Cleanup(func() { sp2.db.Close() })

	sp2.mu.Lock()
	wkA := sp2.st.Workers["worker-restart-a"]
	sp2.mu.Unlock()
	if wkA == nil || wkA.OriginEntry != entryA.ID {
		t.Fatalf("rehydrated worker-restart-a = %+v, want OriginEntry=%q", wkA, entryA.ID)
	}
	fa2.mu.RLock()
	rehydratedA, hasA := fa2.origins[entryA.ID]
	rehydratedP2P := fa2.lastP2P
	fa2.mu.RUnlock()
	if !hasA || rehydratedA.chatID != "oc_r_topic_grp" || rehydratedA.messageID != "om_r_a1" || rehydratedA.rootID != "om_r_root_a" || rehydratedA.threadID != "omt_r_a" {
		t.Fatalf("rehydrated origins[%s] = found:%v %+v", entryA.ID, hasA, rehydratedA)
	}
	if rehydratedP2P.chatID != "oc_r_p2p" {
		t.Fatalf("rehydrated lastP2P = %+v, want oc_r_p2p", rehydratedP2P)
	}

	// Report from worker-restart-a after restart MUST route right back to Topic A.
	if err := sp2.Report("worker-restart-a", "重启后 A 完成了"); err != nil {
		t.Fatalf("Report after restart: %v", err)
	}
	sp2.mu.Lock()
	reportTrigA := sp2.st.Triggers[len(sp2.st.Triggers)-1]
	sp2.mu.Unlock()
	replyA, _ := sp2.Reply(mainThread, "重启后汇报：任务 A 已完成。", reportTrigA.ID, nil, false)
	call := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost &&
			c.Path == "/open-apis/im/v1/messages/om_r_a1/reply" &&
			strings.Contains(extractCardContent(c.Body), "重启后汇报：任务 A 已完成。")
	})
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if m, _ := getIntegrationMessage(sp2.db, replyA.ID, feishuKind); m != nil && m.ExternalID != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	var payload struct {
		ReplyInThread bool `json:"reply_in_thread"`
	}
	if err := json.Unmarshal([]byte(call.Body), &payload); err != nil || !payload.ReplyInThread {
		t.Fatalf("post-restart Topic A reply missing reply_in_thread=true: %s", call.Body)
	}

	// Exceeding the in-memory origins cache cap evicts entryA from memory, yet
	// SQLite feishu_origins fallback still resolves Topic A cleanly.
	fa2.maxMemoryOrigins = 16
	base := time.Now().Add(-time.Hour)
	for i := 0; i < 24; i++ {
		fa2.bindEntryOrigin(fmt.Sprintf("e_evict_%d", i), feishuRoute{
			at:        base.Add(time.Duration(i) * time.Second),
			chatID:    "oc_bulk_p2p",
			chatType:  "p2p",
			messageID: fmt.Sprintf("om_evict_%d", i),
			openID:    "ou_allowed_owner",
		})
	}
	fa2.mu.RLock()
	_, inMem := fa2.origins[entryA.ID]
	fa2.mu.RUnlock()
	if inMem {
		t.Fatalf("expected %s to be evicted from in-memory origins cache after exceeding cap", entryA.ID)
	}
	cfg := FeishuConfig{AppID: "cli_restart_app", AllowOpenIDs: []string{"ou_allowed_owner"}}
	targetAfterEvict := fa2.resolveDeliveryTarget(replyA, cfg)
	if targetAfterEvict.recvType != "chat_id" || targetAfterEvict.recvID != "oc_r_topic_grp" || targetAfterEvict.replyMsgID != "om_r_a1" || !targetAfterEvict.replyInThread {
		t.Fatalf("SQLite fallback after LRU eviction failed: got %+v", targetAfterEvict)
	}

	// Bulk-insert >200 persisted origins in one transaction to verify persistence beyond
	// the legacy 200-item LRU and bounded pruning down to the requested cap.
	tx, err := sp2.db.Begin()
	if err != nil {
		t.Fatalf("begin bulk origins tx: %v", err)
	}
	stmt, err := tx.Prepare(`INSERT INTO feishu_origins(entry_id, app_id, chat_id, chat_type, message_id, root_id, thread_id, open_id, created_at) VALUES(?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		t.Fatalf("prepare bulk origins: %v", err)
	}
	for i := 0; i < 260; i++ {
		if _, err := stmt.Exec(fmt.Sprintf("e_bulk_%d", i), "cli_restart_app", "oc_bulk_p2p", "p2p", fmt.Sprintf("om_bulk_%d", i), "", "", "ou_allowed_owner", base.Add(time.Duration(100+i)*time.Second).Unix()); err != nil {
			t.Fatalf("exec bulk origin %d: %v", i, err)
		}
	}
	_ = stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit bulk origins: %v", err)
	}
	if rec, err := getFeishuOrigin(sp2.db, entryA.ID, "cli_restart_app"); err != nil || rec == nil || rec.MessageID != "om_r_a1" {
		t.Fatalf("entryA should still be queryable with >260 persisted rows: rec=%+v err=%v", rec, err)
	}
	if _, err := pruneFeishuOrigins(sp2.db, 50); err != nil {
		t.Fatalf("pruneFeishuOrigins: %v", err)
	}
	var count int
	if err := sp2.db.QueryRow(`SELECT COUNT(*) FROM feishu_origins`).Scan(&count); err != nil {
		t.Fatalf("count feishu_origins: %v", err)
	}
	if count != 50 {
		t.Fatalf("feishu_origins count after prune(50) = %d, want 50", count)
	}
}

func TestFeishuLegacyWorkerAndNonFeishuOriginsDegradeSafely(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// 1) Legacy SQLite schema without workers.origin_entry or feishu_origins migrates losslessly.
	t.Run("legacy db migration and empty OriginEntry safe fallback", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "herd.db")
		rawDB, err := sql.Open("sqlite", "file:"+dbPath)
		if err != nil {
			t.Fatalf("open legacy sqlite: %v", err)
		}
		legacySchema := `
CREATE TABLE kv (k TEXT PRIMARY KEY, v TEXT NOT NULL);
CREATE TABLE triggers (id TEXT PRIMARY KEY, n INTEGER NOT NULL, at INTEGER NOT NULL, status TEXT NOT NULL, source TEXT NOT NULL, thread TEXT NOT NULL, data TEXT NOT NULL);
CREATE TABLE threads (id TEXT PRIMARY KEY, last_at INTEGER NOT NULL, data TEXT NOT NULL);
CREATE TABLE workers (name TEXT PRIMARY KEY, created_at INTEGER NOT NULL, label TEXT NOT NULL DEFAULT '', data TEXT NOT NULL);
CREATE TABLE entries (id TEXT PRIMARY KEY, n INTEGER NOT NULL, at INTEGER NOT NULL, thread TEXT NOT NULL, data TEXT NOT NULL);
CREATE TABLE timers (id TEXT PRIMARY KEY, data TEXT NOT NULL);
`
		if _, err := rawDB.Exec(legacySchema); err != nil {
			t.Fatalf("create legacy schema: %v", err)
		}
		oldWorkerJSON, _ := json.Marshal(&Worker{
			Name:      "legacy-worker",
			Kind:      "claude",
			Cwd:       dir,
			Task:      "legacy task",
			Thread:    mainThread,
			CreatedBy: routerName,
			CreatedAt: time.Now().Add(-time.Hour),
			Status:    "working",
		})
		if _, err := rawDB.Exec(`INSERT INTO workers(name, created_at, label, data) VALUES(?, ?, '', ?)`, "legacy-worker", time.Now().Unix(), string(oldWorkerJSON)); err != nil {
			t.Fatalf("insert legacy worker: %v", err)
		}
		rawDB.Close()

		ff := newFakeFeishuServer(t)
		s := &Server{token: "tok-legacy", home: dir}
		sp, err := newSuper(s, dir)
		if err != nil {
			t.Fatalf("newSuper on legacy db: %v", err)
		}
		t.Cleanup(func() { sp.db.Close() })
		s.sup = sp

		hasCol, err := tableHasColumn(sp.db, "workers", "origin_entry")
		if err != nil || !hasCol {
			t.Fatalf("migrateDB did not add workers.origin_entry: hasCol=%v err=%v", hasCol, err)
		}
		sp.mu.Lock()
		lw := sp.st.Workers["legacy-worker"]
		sp.mu.Unlock()
		if lw == nil || lw.OriginEntry != "" {
			t.Fatalf("legacy worker = %+v, want non-nil with empty OriginEntry", lw)
		}

		fa := sp.feishu
		fa.baseURLOverride = ff.srv.URL
		fa.httpClient = ff.srv.Client()
		cfg := FeishuConfig{
			Region:           "cn",
			AppID:            "cli_legacy_app",
			AllowOpenIDs:     []string{"ou_allowed_owner"},
			GroupMentionOnly: true,
			InstantChatSync:  true,
		}
		cfgJSON, _ := json.Marshal(cfg)
		_ = sp.secrets.Update(feishuKind, map[string]string{"app_id": "cli_legacy_app", "app_secret": "sec_valid_feishu_test"})
		rec := IntegrationRecord{Kind: feishuKind, Enabled: true, Config: cfgJSON}
		_ = saveIntegration(sp.db, rec)
		sp.integrations.mu.Lock()
		sp.integrations.records[feishuKind] = rec
		sp.integrations.mu.Unlock()
		sink := &managerSink{mgr: sp.integrations, kind: feishuKind}
		fa.mu.Lock()
		fa.activeCfg = cfg
		fa.activeClient = fa.newSDKClient("cli_legacy_app", "sec_valid_feishu_test", "cn")
		fa.activeSink = sink
		fa.botOpenID = "ou_bot_calico"
		fa.mu.Unlock()

		// P2P first, then Topic B becomes lastInbound.
		if err := fa.handleMessageReceive(ctx, makeFeishuTopicMsg(
			"evt_l_p2p", "om_l_p2p", "oc_l_p2p", "p2p", "", "", "ou_allowed_owner", "私聊", false,
		), sink); err != nil {
			t.Fatal(err)
		}
		if err := fa.handleMessageReceive(ctx, makeFeishuTopicMsg(
			"evt_l_grp", "om_l_grp_b", "oc_l_grp_b", "group", "", "omt_l_grp_b", "ou_allowed_owner", "@_user_1 话题 B", true,
		), sink); err != nil {
			t.Fatal(err)
		}

		// Legacy worker (no OriginEntry) finishes: must NEVER cross into Topic B; safely degrades to P2P.
		if err := sp.Report("legacy-worker", "旧任务完成"); err != nil {
			t.Fatalf("Report(legacy-worker): %v", err)
		}
		sp.mu.Lock()
		legacyTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
		sp.mu.Unlock()
		legacyReply, _ := sp.Reply(mainThread, "旧任务已完成。", legacyTrig.ID, nil, false)
		if fa.ShouldInstantSync(legacyReply, false) {
			t.Fatal("ShouldInstantSync must be false for legacy worker without OriginEntry when lastInbound is a group topic")
		}
		rt, rid, rmsg := fa.targetForEntry(legacyReply, cfg)
		if rt != "chat_id" || rid != "oc_l_p2p" || rmsg != "" {
			t.Fatalf("legacy worker fallback = (%q,%q,%q), want (chat_id, oc_l_p2p, \"\")", rt, rid, rmsg)
		}
	})

	// 2) Web UI worker (even quoting a Feishu topic message), timer worker, and read-only
	//    feedback-group worker must NEVER route back into a Feishu group or topic.
	t.Run("web ui, timer, and feedback group workers never leak to Feishu group topic", func(t *testing.T) {
		_, sp, fa, _, sink := setupFeishuTestHarness(t)
		cfg := FeishuConfig{
			Region:           "cn",
			AppID:            "cli_test_app",
			AllowOpenIDs:     []string{"ou_allowed_owner"},
			FeedbackChatIDs:  []string{"oc_feedback_ro"},
			GroupMentionOnly: true,
			InstantChatSync:  true,
		}
		fa.mu.Lock()
		fa.activeCfg = cfg
		fa.mu.Unlock()

		if err := fa.handleMessageReceive(ctx, makeFeishuTopicMsg(
			"evt_guard_p2p", "om_guard_p2p", "oc_guard_p2p", "p2p", "", "", "ou_allowed_owner", "私聊", false,
		), sink); err != nil {
			t.Fatal(err)
		}
		if err := fa.handleMessageReceive(ctx, makeFeishuTopicMsg(
			"evt_guard_grp", "om_guard_grp", "oc_guard_grp", "group", "", "omt_guard", "ou_allowed_owner", "@_user_1 群话题消息", true,
		), sink); err != nil {
			t.Fatal(err)
		}
		sp.mu.Lock()
		grpEntry := sp.st.Entries[len(sp.st.Entries)-1]
		// Web UI human message quoting the Feishu group entry (Channel == "").
		webEntry := sp.addEntryReLocked("user", mainThread, "我在网页端引用群消息派个私密任务", "", "", &Quote{Entry: grpEntry.ID, Who: "你", Text: "群话题消息"})
		webTrig := sp.ingestLocked("chat", mainThread, "you", webEntry.Text, "", "", webEntry.ID)
		webTrig.Status = "delivered"
		sp.routerTurnTriggers = []string{webTrig.ID}
		sp.mu.Unlock()

		wkWeb := spawnSyntheticWorker(sp, "worker-web", mainThread, routerName, "", "")
		if wkWeb.OriginEntry != webEntry.ID {
			t.Fatalf("worker-web OriginEntry = %q, want %q", wkWeb.OriginEntry, webEntry.ID)
		}
		if err := sp.Report("worker-web", "网页端私密任务完成"); err != nil {
			t.Fatal(err)
		}
		sp.mu.Lock()
		webRepTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
		sp.mu.Unlock()
		webRep, _ := sp.Reply(mainThread, "网页端任务做好了。", webRepTrig.ID, nil, false)
		if fa.ShouldInstantSync(webRep, false) {
			t.Fatal("Web UI worker quoting a Feishu message must NOT trigger group instant sync")
		}
		if rt, rid, rmsg := fa.targetForEntry(webRep, cfg); rt != "chat_id" || rid != "oc_guard_p2p" || rmsg != "" {
			t.Fatalf("Web UI worker leaked target = (%q,%q,%q), want P2P oc_guard_p2p", rt, rid, rmsg)
		}

		// Timer turn must NOT inherit the earlier Feishu group topic.
		sp.mu.Lock()
		timerTrig := sp.ingestLocked("timer", mainThread, "timer", "巡检定时任务", "", "", "tm1")
		timerTrig.Status = "delivered"
		sp.routerTurnTriggers = []string{timerTrig.ID}
		sp.mu.Unlock()
		wkTimer := spawnSyntheticWorker(sp, "worker-timer", mainThread, routerName, "", "")
		if wkTimer.OriginEntry != "" {
			t.Fatalf("timer-spawned worker OriginEntry = %q, want empty", wkTimer.OriginEntry)
		}

		// Read-only feedback group turn must NOT inherit any Feishu group origin.
		if err := fa.handleMessageReceive(ctx, makeFeishuTopicMsg(
			"evt_guard_fb", "om_guard_fb", "oc_feedback_ro", "group", "", "omt_fb", "ou_other_member", "@_user_1 群反馈一条问题", true,
		), sink); err != nil {
			t.Fatal(err)
		}
		sp.mu.Lock()
		fbTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
		fbTrig.Status = "delivered"
		sp.routerTurnTriggers = []string{fbTrig.ID}
		sp.mu.Unlock()
		wkFB := spawnSyntheticWorker(sp, "worker-fb", mainThread, routerName, "", "")
		if wkFB.OriginEntry != "" {
			t.Fatalf("feedback-group worker OriginEntry = %q, want empty", wkFB.OriginEntry)
		}
	})
}

func TestFeishuReplyInThread230071DowngradesCleanly(t *testing.T) {
	t.Parallel()
	var attempts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","tenant_access_token":"t-tok","expire":7200}`))
		case r.Method == http.MethodPost && r.URL.Path == "/open-apis/im/v1/messages/om_nothread/reply":
			var buf bytes.Buffer
			_, _ = buf.ReadFrom(r.Body)
			body := buf.String()
			attempts = append(attempts, body)
			var req struct {
				ReplyInThread bool `json:"reply_in_thread"`
			}
			_ = json.Unmarshal([]byte(body), &req)
			if req.ReplyInThread {
				_, _ = w.Write([]byte(`{"code":230071,"msg":"chat does not support reply_in_thread"}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"message_id":"om_fallback_ok"}}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	fa := newFeishuAdapter(nil, nil)
	fa.baseURLOverride = srv.URL
	fa.httpClient = srv.Client()
	client := fa.newSDKClient("cli_app", "sec_app", "cn")

	msgID, err := fa.sendRawCardWithThread(context.Background(), client, "chat_id", "oc_grp", "om_nothread", true, `{"schema":"2.0"}`)
	if err != nil {
		t.Fatalf("sendRawCardWithThread 230071 downgrade failed: %v", err)
	}
	if msgID != "om_fallback_ok" {
		t.Fatalf("msgID = %q, want om_fallback_ok", msgID)
	}
	if len(attempts) != 2 {
		t.Fatalf("expected 2 attempts (in-thread then downgrade), got %d", len(attempts))
	}
}

func TestSuperSpawnOriginAutoCaptureExplicitAndResume(t *testing.T) {
	t.Parallel()
	localNode := &gcMockNode{}
	remoteNode := &gcMockNode{}
	srv, sp := newWorkerGCTestEnv(t, localNode, map[string]*gcMockNode{"worker-box": remoteNode})
	mux := http.NewServeMux()
	srv.superRoutes(mux)

	sp.mu.Lock()
	eA := sp.addEntryLocked("user", mainThread, "话题 A 派活", "", "")
	eA.Channel = feishuKind
	tA := sp.ingestLocked("chat", mainThread, feishuKind, eA.Text, "", "", eA.ID)
	tA.Status = "delivered"
	sp.routerTurnTriggers = []string{tA.ID}

	eB := sp.addEntryLocked("user", mainThread, "话题 B 排队中", "", "")
	eB.Channel = feishuKind
	tB := sp.ingestLocked("chat", mainThread, feishuKind, eB.Text, "", "", eB.ID)
	sp.mu.Unlock()

	callSpawn := func(payload map[string]any) map[string]any {
		t.Helper()
		b, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/api/super/spawn", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer test-tok")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != 202 {
			t.Fatalf("POST /api/super/spawn status=%d body=%s", w.Code, w.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode spawn response: %v", err)
		}
		return out
	}

	// 1) Auto-capture during Router turn A (while Topic B is still queued) captures eA.
	resA := callSpawn(map[string]any{
		"kind": "claude", "machine": "worker-box", "cwd": srv.home, "name": "real-a", "task": "do A", "by": routerName,
	})
	if resA["origin_entry"] != eA.ID {
		t.Fatalf("auto-captured origin_entry = %v, want %q", resA["origin_entry"], eA.ID)
	}

	// 2) Switch active Router turn to Topic B, then explicitly pin --origin to #tA.
	sp.mu.Lock()
	tB.Status = "delivered"
	sp.routerTurnTriggers = []string{tB.ID}
	sp.mu.Unlock()

	resExplicit := callSpawn(map[string]any{
		"kind": "claude", "machine": "worker-box", "cwd": srv.home, "name": "real-explicit-a", "task": "do A explicitly", "by": routerName, "origin": "#" + tA.ID,
	})
	if resExplicit["origin_entry"] != eA.ID {
		t.Fatalf("explicit --origin origin_entry = %v, want %q", resExplicit["origin_entry"], eA.ID)
	}

	// 3) Mark real-a stopped with a resumable session; CLI --resume inherits eA automatically.
	sp.mu.Lock()
	sp.st.Workers["real-a"].Ended = true
	sp.st.Workers["real-a"].Session = "sess-real-a"
	sp.mu.Unlock()

	resResume := callSpawn(map[string]any{
		"resume": "real-a", "task": "continue A", "by": "cli",
	})
	if resResume["origin_entry"] != eA.ID {
		t.Fatalf("resumed worker origin_entry = %v, want inherited %q", resResume["origin_entry"], eA.ID)
	}

	// 4) Router --resume during an ambiguous multi-topic batch ([tA, tB]) without
	//    explicit --origin MUST preserve the worker's prior OriginEntry (eA) rather
	//    than wiping it out when captureActiveOriginLocked returns ("", true).
	sp.mu.Lock()
	sp.st.Workers["real-a"].Ended = true
	sp.st.Workers["real-a"].Session = "sess-real-a"
	sp.routerTurnTriggers = []string{tA.ID, tB.ID}
	sp.mu.Unlock()

	resAmbigResume := callSpawn(map[string]any{
		"resume": "real-a", "task": "continue A during mixed batch", "by": routerName,
	})
	if resAmbigResume["origin_entry"] != eA.ID {
		t.Fatalf("ambiguous-batch resume without --origin wiped origin_entry = %v, want preserved %q", resAmbigResume["origin_entry"], eA.ID)
	}
	sp.mu.Lock()
	if got := sp.st.Workers["real-a"].OriginEntry; got != eA.ID {
		sp.mu.Unlock()
		t.Fatalf("persisted worker OriginEntry after ambiguous resume = %q, want %q", got, eA.ID)
	}
	// Non-chat timer turn resume without --origin also preserves prevOrigin.
	tTimer := sp.ingestLocked("timer", mainThread, "timer", "follow up on real-a", "", "", "tm-resume")
	tTimer.Status = "delivered"
	sp.routerTurnTriggers = []string{tTimer.ID}
	sp.st.Workers["real-a"].Ended = true
	sp.st.Workers["real-a"].Session = "sess-real-a"
	sp.mu.Unlock()

	resTimerResume := callSpawn(map[string]any{
		"resume": "real-a", "task": "timer follow-up", "by": routerName,
	})
	if resTimerResume["origin_entry"] != eA.ID {
		t.Fatalf("timer-turn resume without --origin = %v, want preserved %q", resTimerResume["origin_entry"], eA.ID)
	}

	// 5) Renamed resume during an ambiguous multi-topic batch preserves prevOrigin via session lookup.
	sp.mu.Lock()
	sp.routerTurnTriggers = []string{tA.ID, tB.ID}
	sp.st.Workers["real-a"].Ended = true
	sp.st.Workers["real-a"].Session = "sess-real-a"
	sp.mu.Unlock()

	resRenamedResume := callSpawn(map[string]any{
		"resume": "real-a", "name": "real-a-v2", "task": "renamed resume in mixed batch", "by": routerName,
	})
	if resRenamedResume["origin_entry"] != eA.ID {
		t.Fatalf("renamed ambiguous-batch resume origin_entry = %v, want preserved %q", resRenamedResume["origin_entry"], eA.ID)
	}

	// 6) Explicit --origin on --resume during a mixed batch updates OriginEntry to the new topic (eB).
	sp.mu.Lock()
	sp.routerTurnTriggers = []string{tA.ID, tB.ID}
	sp.st.Workers["real-a-v2"].Ended = true
	sp.st.Workers["real-a-v2"].Session = "sess-real-a-v2"
	sp.mu.Unlock()

	resExplicitResume := callSpawn(map[string]any{
		"resume": "real-a-v2", "task": "re-anchor to B", "by": routerName, "origin": "#" + tB.ID,
	})
	if resExplicitResume["origin_entry"] != eB.ID {
		t.Fatalf("explicit --origin resume origin_entry = %v, want updated %q", resExplicitResume["origin_entry"], eB.ID)
	}
	sp.mu.Lock()
	if got := sp.st.Workers["real-a-v2"].OriginEntry; got != eB.ID {
		sp.mu.Unlock()
		t.Fatalf("persisted worker OriginEntry after explicit --origin resume = %q, want %q", got, eB.ID)
	}

	// 7) Unambiguous single-topic Router turn on --resume without --origin updates to the newly captured anchor (eA).
	sp.routerTurnTriggers = []string{tA.ID}
	sp.st.Workers["real-a-v2"].Ended = true
	sp.st.Workers["real-a-v2"].Session = "sess-real-a-v2"
	sp.mu.Unlock()

	resCapturedResume := callSpawn(map[string]any{
		"resume": "real-a-v2", "task": "back to single-topic A", "by": routerName,
	})
	if resCapturedResume["origin_entry"] != eA.ID {
		t.Fatalf("unambiguous single-topic resume origin_entry = %v, want captured %q", resCapturedResume["origin_entry"], eA.ID)
	}
}

func TestSuperSayFeishuOriginPersistenceRehydrateAndRouting(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ff := newFakeFeishuServer(t)

	newBoot := func() (*Server, *Super, *FeishuAdapter, *http.ServeMux) {
		s := &Server{token: "tok-say-origin", home: dir}
		sp, err := newSuper(s, dir)
		if err != nil {
			t.Fatalf("newSuper: %v", err)
		}
		s.sup = sp
		sp.Seen("http://127.0.0.1:7788")

		fa := sp.feishu
		fa.baseURLOverride = ff.srv.URL
		fa.httpClient = ff.srv.Client()

		cfg := FeishuConfig{
			Region:           "cn",
			AppID:            "cli_say_origin_app",
			AllowOpenIDs:     []string{"ou_allowed_owner"},
			GroupMentionOnly: true,
			InstantChatSync:  true,
		}
		cfgJSON, _ := json.Marshal(cfg)
		_ = sp.secrets.Update(feishuKind, map[string]string{
			"app_id":     "cli_say_origin_app",
			"app_secret": "sec_valid_feishu_test",
		})
		rec := IntegrationRecord{Kind: feishuKind, Enabled: true, Config: cfgJSON}
		_ = saveIntegration(sp.db, rec)
		sp.integrations.mu.Lock()
		sp.integrations.records[feishuKind] = rec
		sp.integrations.mu.Unlock()

		client := fa.newSDKClient("cli_say_origin_app", "sec_valid_feishu_test", "cn")
		sink := &managerSink{mgr: sp.integrations, kind: feishuKind}
		fa.mu.Lock()
		fa.activeCfg = cfg
		fa.activeSecret = "sec_valid_feishu_test"
		fa.activeClient = client
		fa.activeSink = sink
		fa.botOpenID = "ou_bot_calico"
		fa.botName = "Calico Test Bot"
		fa.mu.Unlock()

		mux := http.NewServeMux()
		s.superRoutes(mux)
		return s, sp, fa, mux
	}

	postSay := func(mux *http.ServeMux, payload map[string]any) (string, string) {
		t.Helper()
		b, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/api/super/say", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer tok-say-origin")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("POST /api/super/say status=%d body=%s", w.Code, w.Body.String())
		}
		var out struct {
			Entry   string `json:"entry"`
			Trigger string `json:"trigger"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode say response: %v", err)
		}
		return out.Entry, out.Trigger
	}

	// Verify CLI flag parsing mirrors HTTP /api/super/say Feishu anchor fields.
	cliBody, err := parseSay([]string{
		"--source-channel", "feishu",
		"--source-chat-id", "oc_cli_grp",
		"--source-chat-type", "group",
		"--source-message-id", "om_cli_msg1",
		"--source-root-id", "om_cli_root1",
		"--source-thread-id", "omt_cli_thr1",
		"--source-open-id", "ou_allowed_owner",
		"hello from cli collector",
	}, nil, true)
	if err != nil {
		t.Fatalf("parseSay with source anchor flags: %v", err)
	}
	if cliBody["source_chat_id"] != "oc_cli_grp" || cliBody["source_message_id"] != "om_cli_msg1" ||
		cliBody["source_root_id"] != "om_cli_root1" || cliBody["source_thread_id"] != "omt_cli_thr1" ||
		cliBody["source_chat_type"] != "group" || cliBody["source_open_id"] != "ou_allowed_owner" {
		t.Fatalf("parseSay body mismatch: %+v", cliBody)
	}

	// Boot 1: inject Feishu-originated messages via POST /api/super/say (both flat
	// source_* fields and structured reply_target), plus non-Feishu / display-only
	// messages that must NOT write feishu_origins.
	_, sp1, fa1, mux1 := newBoot()

	// 1) Flat source_* group topic message (explicit chat_type omitted -> defaults safely to "group").
	eTopic, tTopic := postSay(mux1, map[string]any{
		"text":              "请帮我排查这个群话题里的超时告警",
		"source_label":      "Bridge · #ops",
		"source_url":        "https://chat.example.com/c/oc_say_topic_grp/m/om_say_topic_1",
		"source_chat_id":    "oc_say_topic_grp",
		"source_message_id": "om_say_topic_1",
		"source_root_id":    "om_say_topic_root",
		"source_thread_id":  "omt_say_topic_1",
		"source_open_id":    "ou_allowed_owner",
	})

	// 2) Structured reply_target group message (non-thread quote-reply group).
	eGroup, _ := postSay(mux1, map[string]any{
		"text": "普通群消息带 reply_target 锚点",
		"reply_target": map[string]any{
			"channel":    "feishu",
			"chat_id":    "oc_say_plain_grp",
			"chat_type":  "group",
			"message_id": "om_say_plain_1",
		},
	})

	// 3) Negative guards: display-only source_url, missing message_id, and non-feishu channel must NOT write feishu_origins.
	eDisplayOnly, _ := postSay(mux1, map[string]any{
		"text":         "仅带只读展示徽章，不应写飞书锚点",
		"source_label": "Bridge · #readonly",
		"source_url":   "https://chat.example.com/channels/ops/msg/999",
	})
	eMissingMsgID, _ := postSay(mux1, map[string]any{
		"text":           "缺少 message_id，不应写飞书锚点",
		"source_chat_id": "oc_say_incomplete",
	})
	eOtherChannel, _ := postSay(mux1, map[string]any{
		"text":              "其他渠道消息，不应写飞书锚点",
		"source_channel":    "slack",
		"source_chat_id":    "oc_not_feishu",
		"source_message_id": "om_not_feishu",
	})

	// Verify SQLite feishu_origins persistence immediately on Boot 1.
	recTopic, err := getFeishuOrigin(sp1.db, eTopic, "cli_say_origin_app")
	if err != nil || recTopic == nil {
		t.Fatalf("feishu_origins missing %s: rec=%+v err=%v", eTopic, recTopic, err)
	}
	if recTopic.ChatID != "oc_say_topic_grp" || recTopic.ChatType != "group" ||
		recTopic.MessageID != "om_say_topic_1" || recTopic.RootID != "om_say_topic_root" ||
		recTopic.ThreadID != "omt_say_topic_1" || recTopic.OpenID != "ou_allowed_owner" {
		t.Fatalf("unexpected persisted topic origin: %+v", recTopic)
	}
	recGroup, err := getFeishuOrigin(sp1.db, eGroup, "cli_say_origin_app")
	if err != nil || recGroup == nil || recGroup.ChatID != "oc_say_plain_grp" || recGroup.ChatType != "group" || recGroup.MessageID != "om_say_plain_1" {
		t.Fatalf("unexpected persisted group origin: rec=%+v err=%v", recGroup, err)
	}
	for label, eid := range map[string]string{
		"display-only":  eDisplayOnly,
		"missing-msgid": eMissingMsgID,
		"other-channel": eOtherChannel,
	} {
		if r, err := getFeishuOrigin(sp1.db, eid, "cli_say_origin_app"); err != nil || r != nil {
			t.Fatalf("%s entry %s unexpectedly persisted in feishu_origins: rec=%+v err=%v", label, eid, r, err)
		}
	}

	// Group origins written via /api/super/say must NEVER pollute lastInbound / lastP2P
	// or become an unanchored fallback destination.
	fa1.mu.RLock()
	lastIn1, lastP2P1 := fa1.lastInbound, fa1.lastP2P
	fa1.mu.RUnlock()
	if lastIn1.chatID != "" || lastP2P1.chatID != "" {
		t.Fatalf("super/say group origins must not mutate lastInbound/lastP2P: lastInbound=%+v lastP2P=%+v", lastIn1, lastP2P1)
	}
	cfg := FeishuConfig{AppID: "cli_say_origin_app", AllowOpenIDs: []string{"ou_allowed_owner"}, InstantChatSync: true}
	if rt, rid, rmsg := fa1.targetForEntry(nil, cfg); rt != "open_id" || rid != "ou_allowed_owner" || rmsg != "" {
		t.Fatalf("unanchored fallback leaked to group on boot 1: (%q,%q,%q)", rt, rid, rmsg)
	}

	// Verify direct reply before restart routes precisely to the topic thread.
	preReply, _ := sp1.Reply(mainThread, "收到，正在排查群话题里的超时告警。", eTopic, nil, false)
	preTarget := fa1.resolveDeliveryTarget(preReply, cfg)
	if preTarget.recvType != "chat_id" || preTarget.recvID != "oc_say_topic_grp" || preTarget.replyMsgID != "om_say_topic_1" || !preTarget.replyInThread {
		t.Fatalf("pre-restart target = %+v, want topic group thread reply", preTarget)
	}
	ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost &&
			c.Path == "/open-apis/im/v1/messages/om_say_topic_1/reply" &&
			strings.Contains(extractCardContent(c.Body), "正在排查群话题里的超时告警")
	})

	// Spawn a worker during the injected topic trigger turn so we also verify
	// worker report routing across restart.
	sp1.mu.Lock()
	if tr := sp1.findTriggerLocked(tTopic); tr != nil {
		tr.Status = "delivered"
	}
	sp1.routerTurnTriggers = []string{tTopic}
	sp1.mu.Unlock()
	wk := spawnSyntheticWorker(sp1, "worker-say-topic", mainThread, routerName, "", "")
	if wk.OriginEntry != eTopic {
		t.Fatalf("worker OriginEntry = %q, want %q", wk.OriginEntry, eTopic)
	}

	sp1.flush()
	if err := sp1.db.Close(); err != nil {
		t.Fatalf("close boot 1 db: %v", err)
	}

	// Boot 2: reopen the same herd.db — rehydrateOrigins MUST load the /api/super/say
	// Feishu origins while still strictly preventing group chats from becoming fallback targets.
	_, sp2, fa2, _ := newBoot()
	t.Cleanup(func() { sp2.db.Close() })

	fa2.mu.RLock()
	reTopic, hasTopic := fa2.origins[eTopic]
	reGroup, hasGroup := fa2.origins[eGroup]
	reLastP2P := fa2.lastP2P
	fa2.mu.RUnlock()
	if !hasTopic || reTopic.chatID != "oc_say_topic_grp" || reTopic.chatType != "group" ||
		reTopic.messageID != "om_say_topic_1" || reTopic.rootID != "om_say_topic_root" || reTopic.threadID != "omt_say_topic_1" {
		t.Fatalf("rehydrated topic origin mismatch: has=%v %+v", hasTopic, reTopic)
	}
	if !hasGroup || reGroup.chatID != "oc_say_plain_grp" || reGroup.chatType != "group" || reGroup.messageID != "om_say_plain_1" {
		t.Fatalf("rehydrated plain group origin mismatch: has=%v %+v", hasGroup, reGroup)
	}
	if reLastP2P.chatID != "" {
		t.Fatalf("group-only rehydrate must not populate lastP2P, got %+v", reLastP2P)
	}

	// Unanchored reply & async notice after restart MUST NOT leak to either group;
	// they must fall back safely to AllowOpenIDs[0], and ShouldInstantSync must stay false.
	unanchoredReply, _ := sp2.Reply(mainThread, "重启后的无锚点通知", "", nil, false)
	if fa2.ShouldInstantSync(unanchoredReply, false) {
		t.Fatal("ShouldInstantSync must be false for unanchored reply after group-only /api/super/say rehydrate")
	}
	if rt, rid, rmsg := fa2.targetForEntry(unanchoredReply, cfg); rt != "open_id" || rid != "ou_allowed_owner" || rmsg != "" {
		t.Fatalf("post-restart unanchored reply leaked to group: (%q,%q,%q)", rt, rid, rmsg)
	}
	if rt, rid, rmsg := fa2.targetForEntry(nil, cfg); rt != "open_id" || rid != "ou_allowed_owner" || rmsg != "" {
		t.Fatalf("post-restart async notice leaked to group: (%q,%q,%q)", rt, rid, rmsg)
	}
	// With empty AllowOpenIDs and only group origins in DB, CanSendFallback must be false.
	fa2.mgr.mu.Lock()
	noAllowCfg, _ := json.Marshal(FeishuConfig{Region: "cn", AppID: "cli_say_origin_app", InstantChatSync: true})
	noAllowRec := fa2.mgr.records[feishuKind]
	noAllowRec.Config = noAllowCfg
	fa2.mgr.records[feishuKind] = noAllowRec
	fa2.mgr.mu.Unlock()
	if fa2.CanSendFallback() {
		t.Fatal("CanSendFallback must be false when only group /api/super/say origins exist and AllowOpenIDs is empty")
	}
	// Restore AllowOpenIDs for outbound card verification below.
	fa2.mgr.mu.Lock()
	restoredCfg, _ := json.Marshal(cfg)
	noAllowRec.Config = restoredCfg
	fa2.mgr.records[feishuKind] = noAllowRec
	fa2.mgr.mu.Unlock()

	// Worker report after restart MUST trace via worker.OriginEntry -> eTopic -> rehydrated
	// feishu_origins and reply directly in the originating group topic thread.
	if err := sp2.Report("worker-say-topic", "超时根因已定位并修复"); err != nil {
		t.Fatalf("Report(worker-say-topic): %v", err)
	}
	sp2.mu.Lock()
	repTrig := sp2.st.Triggers[len(sp2.st.Triggers)-1]
	sp2.mu.Unlock()
	postWorkerReply, _ := sp2.Reply(mainThread, "重启后汇报：群话题里的超时告警已修复。", repTrig.ID, nil, false)
	if !fa2.ShouldInstantSync(postWorkerReply, false) {
		t.Fatal("ShouldInstantSync must be true for worker report tracing to rehydrated /api/super/say Feishu origin")
	}
	postTarget := fa2.resolveDeliveryTarget(postWorkerReply, cfg)
	if postTarget.recvType != "chat_id" || postTarget.recvID != "oc_say_topic_grp" || postTarget.replyMsgID != "om_say_topic_1" || !postTarget.replyInThread {
		t.Fatalf("post-restart worker reply target = %+v, want topic group thread reply", postTarget)
	}
	call := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost &&
			c.Path == "/open-apis/im/v1/messages/om_say_topic_1/reply" &&
			strings.Contains(extractCardContent(c.Body), "群话题里的超时告警已修复")
	})
	var body struct {
		ReplyInThread bool `json:"reply_in_thread"`
	}
	if err := json.Unmarshal([]byte(call.Body), &body); err != nil || !body.ReplyInThread {
		t.Fatalf("post-restart /api/super/say topic reply must set reply_in_thread=true, got body=%s", call.Body)
	}

	// Direct reply to the plain (non-thread) group message after restart quotes om_say_plain_1 with reply_in_thread=false.
	plainReply, _ := sp2.Reply(mainThread, "普通群消息的精准回复。", eGroup, nil, false)
	plainTarget := fa2.resolveDeliveryTarget(plainReply, cfg)
	if plainTarget.recvType != "chat_id" || plainTarget.recvID != "oc_say_plain_grp" || plainTarget.replyMsgID != "om_say_plain_1" || plainTarget.replyInThread {
		t.Fatalf("post-restart plain group target = %+v, want chat_id/oc_say_plain_grp/om_say_plain_1 replyInThread=false", plainTarget)
	}
	callPlain := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost &&
			c.Path == "/open-apis/im/v1/messages/om_say_plain_1/reply" &&
			strings.Contains(extractCardContent(c.Body), "普通群消息的精准回复")
	})
	var bodyPlain struct {
		ReplyInThread bool `json:"reply_in_thread"`
	}
	if err := json.Unmarshal([]byte(callPlain.Body), &bodyPlain); err != nil || bodyPlain.ReplyInThread {
		t.Fatalf("post-restart plain group reply should set reply_in_thread=false, got body=%s", callPlain.Body)
	}
}
