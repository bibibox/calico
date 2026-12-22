package calico

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

func makeFeishuGroupReplyMsg(eventID, msgID, chatID, parentID, rootID, threadID, openID, msgType, content string, withMention bool) *larkim.P2MessageReceiveV1 {
	if msgType == "" {
		msgType = "text"
	}
	msg := &larkim.EventMessage{
		MessageId:   strPtr(msgID),
		ChatId:      strPtr(chatID),
		ChatType:    strPtr("group"),
		MessageType: strPtr(msgType),
		Content:     strPtr(content),
	}
	if parentID != "" {
		msg.ParentId = strPtr(parentID)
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

func makeFeishuGroupTextMsg(eventID, msgID, chatID, parentID, rootID, threadID, openID, text string, withMention bool) *larkim.P2MessageReceiveV1 {
	body, _ := json.Marshal(map[string]string{"text": text})
	return makeFeishuGroupReplyMsg(eventID, msgID, chatID, parentID, rootID, threadID, openID, "text", string(body), withMention)
}

func TestFeishuGroupMentionOnlyThreadFollowUpPositiveAndGuards(t *testing.T) {
	t.Parallel()
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	sp.integrations.humanBurst = 50
	ctx := context.Background()

	// Configure two allowlisted owners so multi-owner thread follow-up is also exercised.
	cfg := FeishuConfig{
		Region:           "cn",
		AppID:            "cli_test_app",
		AllowOpenIDs:     []string{"ou_allowed_owner", "ou_allowed_coowner"},
		GroupMentionOnly: true,
		InstantChatSync:  true,
	}
	cfgJSON, _ := json.Marshal(cfg)
	rec := IntegrationRecord{Kind: feishuKind, Enabled: true, Config: cfgJSON}
	_ = saveIntegration(sp.db, rec)
	sp.integrations.mu.Lock()
	sp.integrations.records[feishuKind] = rec
	sp.integrations.mu.Unlock()
	fa.mu.Lock()
	fa.activeCfg = cfg
	fa.mu.Unlock()

	entryCount := func() int {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		return len(sp.st.Entries)
	}
	lastEntry := func() Entry {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		return *sp.st.Entries[len(sp.st.Entries)-1]
	}

	// 1) Baseline: standalone normal group message without @Calico is dropped.
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_base_drop", "om_base_1", "oc_grp_work", "", "", "", "ou_allowed_owner", "随便聊聊今天天气", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	if entryCount() != 0 {
		t.Fatalf("unparticipated standalone group message should be dropped, entries=%d", entryCount())
	}

	// 2) Owner @Calico in Topic A (thread_id + root_id).
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_topic_a_at", "om_ta_1", "oc_grp_work", "", "om_ta_root", "omt_topic_a", "ou_allowed_owner", "@_user_1 帮我排查下构建失败", true,
	), sink); err != nil {
		t.Fatal(err)
	}
	if entryCount() != 1 || lastEntry().Text != "帮我排查下构建失败" {
		t.Fatalf("expected initial @Calico message to be accepted, got count=%d", entryCount())
	}
	topicAEntryID := lastEntry().ID

	// 3) Owner follows up in Topic A WITHOUT @Calico (even before Calico replies) -> accepted,
	//    and Calico's reply to that follow-up routes straight back into Topic A with reply_in_thread=true.
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_topic_a_follow1", "om_ta_2", "oc_grp_work", "", "om_ta_root", "omt_topic_a", "ou_allowed_owner", "顺便把单测日志也看一眼", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	if entryCount() != 2 || lastEntry().Text != "顺便把单测日志也看一眼" {
		t.Fatalf("expected thread follow-up without @Calico to be accepted, got count=%d", entryCount())
	}
	followUpEntryID := lastEntry().ID
	followUpTarget := fa.resolveDeliveryTarget(&Entry{ID: "e_synth_reply", Re: &Quote{Entry: followUpEntryID}}, cfg)
	if followUpTarget.recvType != "chat_id" || followUpTarget.recvID != "oc_grp_work" || followUpTarget.replyMsgID != "om_ta_2" || !followUpTarget.replyInThread {
		t.Fatalf("reply to no-mention thread follow-up must route back in-thread: got %+v", followUpTarget)
	}

	// 4) Second allowlisted member follows up in Topic A with an image (cannot carry @mention) -> accepted.
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupReplyMsg(
		"evt_topic_a_img", "om_ta_3", "oc_grp_work", "", "om_ta_root", "omt_topic_a", "ou_allowed_coowner", "image", `{"image_key":"img_err_shot"}`, false,
	), sink); err != nil {
		t.Fatal(err)
	}
	if entryCount() != 3 || !strings.Contains(lastEntry().Text, "附件：") {
		t.Fatalf("expected image follow-up in participated thread to be accepted, got count=%d text=%q", entryCount(), lastEntry().Text)
	}

	// 5) Calico replies into Topic A; verify reply lands in thread and its message_id is tracked as bot_msg.
	replyA, _ := sp.Reply(mainThread, "定位到是缓存竞态导致的失败。", topicAEntryID, nil, false)
	ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost &&
			c.Path == "/open-apis/im/v1/messages/om_ta_1/reply" &&
			strings.Contains(extractCardContent(c.Body), "定位到是缓存竞态导致的失败。")
	})
	var botReplyMsgID string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if m, _ := getIntegrationMessage(sp.db, replyA.ID, feishuKind); m != nil && m.ExternalID != "" {
			botReplyMsgID = m.ExternalID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if botReplyMsgID == "" {
		t.Fatal("timed out waiting for outbound bot reply message_id to persist")
	}

	// 6) Direct quote of Calico's card WITHOUT @Calico (even with empty thread_id/root_id) -> accepted & card text recovered.
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_quote_bot", "om_quote_bot_1", "oc_grp_work", botReplyMsgID, "", "", "ou_allowed_owner", "那直接给个修复补丁吧", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	if entryCount() != 5 { // 3 user entries + 1 calico reply + 1 new user entry
		t.Fatalf("expected direct quote of bot message to be accepted, count=%d", entryCount())
	}
	quotedEntry := lastEntry()
	if !strings.Contains(quotedEntry.Text, "定位到是缓存竞态导致的失败。") || !strings.Contains(quotedEntry.Text, "那直接给个修复补丁吧") {
		t.Fatalf("quoted bot card entry missing expected content: %q", quotedEntry.Text)
	}

	// 7) Normal (non-topic) group reply chain: owner @Calico on top-level message (root_id="" thread_id=""),
	//    then replies in the chain with root_id=om_plain_root without @Calico -> accepted.
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_plain_at", "om_plain_root", "oc_grp_work", "", "", "", "ou_allowed_owner", "@_user_1 帮我总结下发布清单", true,
	), sink); err != nil {
		t.Fatal(err)
	}
	if entryCount() != 6 {
		t.Fatalf("expected plain group @Calico to be accepted, count=%d", entryCount())
	}
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_plain_hop1", "om_plain_hop1", "oc_grp_work", "om_plain_root", "om_plain_root", "", "ou_allowed_owner", "补一条：回滚脚本也要核对", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	if entryCount() != 7 || lastEntry().Text != "补一条：回滚脚本也要核对" {
		t.Fatalf("expected follow-up on participated root_id to be accepted, count=%d text=%q", entryCount(), lastEntry().Text)
	}
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_plain_hop2", "om_plain_hop2", "oc_grp_work", "om_plain_hop1", "om_plain_root", "", "ou_allowed_owner", "再加一条灰度监控", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	if entryCount() != 8 || lastEntry().Text != "再加一条灰度监控" {
		t.Fatalf("expected multi-hop follow-up on participated root_id to be accepted, count=%d", entryCount())
	}

	// 8) Mid-chain @Calico: owner @Calico inside an existing reply chain (root_id=om_mid_root),
	//    then follows up in that same root_id chain without @Calico -> accepted.
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_mid_at", "om_mid_2", "oc_grp_work", "om_mid_root", "om_mid_root", "", "ou_allowed_owner", "@_user_1 看看这条讨论的结论", true,
	), sink); err != nil {
		t.Fatal(err)
	}
	if entryCount() != 9 {
		t.Fatalf("expected mid-chain @Calico to be accepted, count=%d", entryCount())
	}
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_mid_follow", "om_mid_3", "oc_grp_work", "om_mid_2", "om_mid_root", "", "ou_allowed_owner", "顺便列出行动项", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	if entryCount() != 10 {
		t.Fatalf("expected mid-chain follow-up on root_id to be accepted, count=%d", entryCount())
	}

	// 9) Negative guards: all of the following MUST be silently dropped (count stays 10).
	negCases := []struct {
		name string
		ev   *larkim.P2MessageReceiveV1
	}{
		{
			name: "standalone message in same group without mention",
			ev:   makeFeishuGroupTextMsg("evt_neg_1", "om_neg_1", "oc_grp_work", "", "", "", "ou_allowed_owner", "群里新开的一句闲聊", false),
		},
		{
			name: "unfamiliar thread in same group without mention",
			ev:   makeFeishuGroupTextMsg("evt_neg_2", "om_neg_2", "oc_grp_work", "om_other_root", "om_other_root", "omt_topic_stranger", "ou_allowed_owner", "陌生话题里的讨论", false),
		},
		{
			name: "quoting unrelated colleague message without mention",
			ev:   makeFeishuGroupTextMsg("evt_neg_3", "om_neg_3", "oc_grp_work", "om_colleague_msg", "om_colleague_msg", "", "ou_allowed_owner", "赞同这个方案", false),
		},
		{
			name: "cross-chat thread_id spoofing without mention",
			ev:   makeFeishuGroupTextMsg("evt_neg_4", "om_neg_4", "oc_other_group", "", "om_ta_root", "omt_topic_a", "ou_allowed_owner", "跨群同 thread_id", false),
		},
		{
			name: "cross-chat bot parent_id spoofing without mention",
			ev:   makeFeishuGroupTextMsg("evt_neg_5", "om_neg_5", "oc_other_group", botReplyMsgID, "", "", "ou_allowed_owner", "跨群引用 bot 消息", false),
		},
		{
			name: "non-allowlisted member in participated thread without mention",
			ev:   makeFeishuGroupTextMsg("evt_neg_6", "om_neg_6", "oc_grp_work", "", "om_ta_root", "omt_topic_a", "ou_stranger", "我也来插一句", false),
		},
		{
			name: "non-allowlisted member quoting bot card without mention",
			ev:   makeFeishuGroupTextMsg("evt_neg_7", "om_neg_7", "oc_grp_work", botReplyMsgID, "om_ta_root", "omt_topic_a", "ou_stranger", "帮我也改一下", false),
		},
		{
			name: "non-allowlisted member in participated thread WITH mention",
			ev:   makeFeishuGroupTextMsg("evt_neg_8", "om_neg_8", "oc_grp_work", "", "om_ta_root", "omt_topic_a", "ou_stranger", "@_user_1 帮我执行命令", true),
		},
		{
			name: "empty sender open_id in participated thread",
			ev:   makeFeishuGroupTextMsg("evt_neg_9", "om_neg_9", "oc_grp_work", "", "om_ta_root", "omt_topic_a", "", "匿名发言", false),
		},
	}
	for _, tc := range negCases {
		if err := fa.handleMessageReceive(ctx, tc.ev, sink); err != nil {
			t.Fatalf("%s: unexpected err: %v", tc.name, err)
		}
		if got := entryCount(); got != 10 {
			t.Fatalf("%s: must be dropped, but entry count changed from 10 to %d (last=%+v)", tc.name, got, lastEntry())
		}
	}
}

func TestFeishuFeedbackGroupStrictlyMentionOnlyUnaffected(t *testing.T) {
	t.Parallel()
	_, sp, fa, _, sink := setupFeishuTestHarness(t)
	sp.integrations.humanBurst = 50
	ctx := context.Background()

	cfg := FeishuConfig{
		Region:           "cn",
		AppID:            "cli_test_app",
		AllowOpenIDs:     []string{"ou_allowed_owner"},
		FeedbackChatIDs:  []string{"oc_feedback_strict"},
		GroupMentionOnly: true,
		InstantChatSync:  true,
	}
	cfgJSON, _ := json.Marshal(cfg)
	rec := IntegrationRecord{Kind: feishuKind, Enabled: true, Config: cfgJSON}
	_ = saveIntegration(sp.db, rec)
	sp.integrations.mu.Lock()
	sp.integrations.records[feishuKind] = rec
	sp.integrations.mu.Unlock()
	fa.mu.Lock()
	fa.activeCfg = cfg
	fa.mu.Unlock()

	counts := func() (entries, triggers int) {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		return len(sp.st.Entries), len(sp.st.Triggers)
	}

	// 1) Non-allowlisted colleague @Calico in feedback group thread -> accepted as read-only advisory trigger.
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_fb_at", "om_fb_u1", "oc_feedback_strict", "", "om_fb_root", "omt_fb_1", "ou_colleague_named", "@_user_1 导出页面按钮有点歪", true,
	), sink); err != nil {
		t.Fatal(err)
	}
	e0, t0 := counts()
	if e0 != 0 || t0 != 1 {
		t.Fatalf("expected 0 entries and 1 feedback trigger, got entries=%d triggers=%d", e0, t0)
	}

	// 2) Confirmed feedback reply posted into feedback group via ReplyFeedbackGroup.
	receipt, err := fa.ReplyFeedbackGroup(ctx, "oc_feedback_strict", "om_fb_u1", "收到，已排期处理")
	if err != nil || receipt.ExternalID == "" {
		t.Fatalf("ReplyFeedbackGroup failed: receipt=%+v err=%v", receipt, err)
	}

	// 3) Allowlisted owner explicitly @Calico in a feedback group thread (persists in feishu_origins).
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_fb_owner_at", "om_fb_owner_1", "oc_feedback_strict", "", "om_fb_owner_root", "omt_fb_owner", "ou_allowed_owner", "@_user_1 查下版本号", true,
	), sink); err != nil {
		t.Fatal(err)
	}
	e1, t1 := counts()
	if e1 != 1 || t1 != 2 {
		t.Fatalf("expected owner @Calico in feedback group to succeed, got entries=%d triggers=%d", e1, t1)
	}

	// 4) Safety redline: in feedback_chat_ids, NONE of the following without @Calico may pass —
	//    neither non-allowlisted members nor allowlisted owners, even inside the same thread
	//    or directly quoting Calico's ReplyFeedbackGroup message.
	blocked := []struct {
		name string
		ev   *larkim.P2MessageReceiveV1
	}{
		{
			name: "colleague follow-up in feedback thread without mention",
			ev:   makeFeishuGroupTextMsg("evt_fb_blk_1", "om_fb_blk_1", "oc_feedback_strict", "om_fb_u1", "om_fb_root", "omt_fb_1", "ou_colleague_named", "顺便补充个截图说明", false),
		},
		{
			name: "colleague quoting bot feedback reply without mention",
			ev:   makeFeishuGroupTextMsg("evt_fb_blk_2", "om_fb_blk_2", "oc_feedback_strict", receipt.ExternalID, "om_fb_root", "omt_fb_1", "ou_colleague_named", "谢谢大概啥时候好", false),
		},
		{
			name: "owner follow-up in feedback thread without mention",
			ev:   makeFeishuGroupTextMsg("evt_fb_blk_3", "om_fb_blk_3", "oc_feedback_strict", "om_fb_owner_1", "om_fb_owner_root", "omt_fb_owner", "ou_allowed_owner", "这条我跟群友同步下", false),
		},
		{
			name: "owner quoting bot feedback reply without mention",
			ev:   makeFeishuGroupTextMsg("evt_fb_blk_4", "om_fb_blk_4", "oc_feedback_strict", receipt.ExternalID, "", "", "ou_allowed_owner", "收到辛苦", false),
		},
	}
	for _, tc := range blocked {
		if err := fa.handleMessageReceive(ctx, tc.ev, sink); err != nil {
			t.Fatalf("%s: unexpected err: %v", tc.name, err)
		}
		eNow, tNow := counts()
		if eNow != e1 || tNow != t1 {
			t.Fatalf("%s: feedback group must strictly require @Calico; got entries=%d(want %d) triggers=%d(want %d)", tc.name, eNow, e1, tNow, t1)
		}
	}

	// 5) Dynamic config change: a normal group that already had a participated thread
	//    becomes strictly mention-only the moment it is added to feedback_chat_ids.
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_norm_then_fb_1", "om_ntf_1", "oc_becomes_fb", "", "om_ntf_root", "omt_ntf", "ou_allowed_owner", "@_user_1 先在普通群聊两句", true,
	), sink); err != nil {
		t.Fatal(err)
	}
	e2, t2 := counts()
	if e2 != e1+1 {
		t.Fatalf("expected normal group @Calico to succeed, entries=%d", e2)
	}
	fa.mu.Lock()
	fa.activeCfg.FeedbackChatIDs = append(fa.activeCfg.FeedbackChatIDs, "oc_becomes_fb")
	fa.mu.Unlock()
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_norm_then_fb_2", "om_ntf_2", "oc_becomes_fb", "om_ntf_1", "om_ntf_root", "omt_ntf", "ou_allowed_owner", "切换成反馈群后不 @ 不应触发", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	e3, t3 := counts()
	if e3 != e2 || t3 != t2 {
		t.Fatalf("chat newly added to feedback_chat_ids must immediately reject non-mention follow-up: entries=%d/%d triggers=%d/%d", e3, e2, t3, t2)
	}
}

func TestFeishuGroupThreadFollowUpRestartRecoveryLRUFallbackAndAppIsolation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ctx := context.Background()

	// Custom fake Feishu server where replying to om_plain_creates_thread returns
	// a brand-new server-assigned thread_id ("omt_server_created") in resp.Data,
	// simulating Feishu creating a thread on bot reply.
	var seqMu sync.Mutex
	replySeq := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","tenant_access_token":"t-fake-token","expire":7200}`))
		case r.URL.Path == "/open-apis/bot/v3/info":
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","bot":{"app_name":"Calico Test Bot","open_id":"ou_bot_calico"}}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/reply"):
			seqMu.Lock()
			replySeq++
			msgID := fmt.Sprintf("om_bot_srv_%d", replySeq)
			seqMu.Unlock()
			data := map[string]any{"message_id": msgID, "chat_id": "oc_restart_grp"}
			if strings.Contains(r.URL.Path, "/om_plain_creates_thread/") {
				data["root_id"] = "om_plain_creates_thread"
				data["thread_id"] = "omt_server_created"
			} else if strings.Contains(r.URL.Path, "/om_r_t1/") {
				data["root_id"] = "om_r_root_1"
				data["thread_id"] = "omt_r_1"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "ok", "data": data})
		case r.Method == http.MethodPost && r.URL.Path == "/open-apis/im/v1/messages":
			seqMu.Lock()
			replySeq++
			msgID := fmt.Sprintf("om_bot_create_%d", replySeq)
			seqMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "msg": "ok", "data": map[string]any{"message_id": msgID}})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/reactions"):
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"reaction_id":"r_1"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/open-apis/im/v1/messages":
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"items":[],"has_more":false}}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages/"):
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"code":230011,"msg":"message not found"}`))
		default:
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"code":404,"msg":"not found"}`))
		}
	}))
	t.Cleanup(srv.Close)

	newBoot := func(appID string) (*Super, *FeishuAdapter, EventSink) {
		s := &Server{token: "tok-thread-restart", home: dir}
		sp, err := newSuper(s, dir)
		if err != nil {
			t.Fatalf("newSuper: %v", err)
		}
		sp.integrations.humanBurst = 50
		s.sup = sp
		sp.Seen("http://127.0.0.1:7788")

		fa := sp.feishu
		fa.baseURLOverride = srv.URL
		fa.httpClient = srv.Client()

		cfg := FeishuConfig{
			Region:           "cn",
			AppID:            appID,
			AllowOpenIDs:     []string{"ou_allowed_owner"},
			FeedbackChatIDs:  []string{"oc_restart_fb"},
			GroupMentionOnly: true,
			InstantChatSync:  true,
		}
		cfgJSON, _ := json.Marshal(cfg)
		_ = sp.secrets.Update(feishuKind, map[string]string{
			"app_id":     appID,
			"app_secret": "sec_valid_feishu_test",
		})
		rec := IntegrationRecord{Kind: feishuKind, Enabled: true, Config: cfgJSON}
		_ = saveIntegration(sp.db, rec)
		sp.integrations.mu.Lock()
		sp.integrations.records[feishuKind] = rec
		sp.integrations.mu.Unlock()

		client := fa.newSDKClient(appID, "sec_valid_feishu_test", "cn")
		sink := &managerSink{mgr: sp.integrations, kind: feishuKind}
		fa.mu.Lock()
		fa.activeCfg = cfg
		fa.activeSecret = "sec_valid_feishu_test"
		fa.activeClient = client
		fa.activeSink = sink
		fa.botOpenID = "ou_bot_calico"
		fa.botName = "Calico Test Bot"
		fa.mu.Unlock()
		return sp, fa, sink
	}

	// ---------------- Boot 1 ----------------
	sp1, fa1, sink1 := newBoot("cli_app_v1")

	// A) Topic wakeup + bot reply card in oc_restart_grp.
	if err := fa1.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_b1_t1", "om_r_t1", "oc_restart_grp", "", "om_r_root_1", "omt_r_1", "ou_allowed_owner", "@_user_1 重启前话题一", true,
	), sink1); err != nil {
		t.Fatal(err)
	}
	sp1.mu.Lock()
	eT1 := sp1.st.Entries[len(sp1.st.Entries)-1]
	sp1.mu.Unlock()
	replyT1, _ := sp1.Reply(mainThread, "话题一的卡片回复。", eT1.ID, nil, false)
	var botMsgT1 string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if m, _ := getIntegrationMessage(sp1.db, replyT1.ID, feishuKind); m != nil && m.ExternalID != "" {
			botMsgT1 = m.ExternalID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if botMsgT1 == "" {
		t.Fatal("timed out waiting for botMsgT1")
	}

	// B) Plain group message whose bot reply receives a new server-assigned thread_id ("omt_server_created").
	if err := fa1.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_b1_plain", "om_plain_creates_thread", "oc_restart_grp", "", "", "", "ou_allowed_owner", "@_user_1 普通群里拉起一个回复", true,
	), sink1); err != nil {
		t.Fatal(err)
	}
	sp1.mu.Lock()
	ePlain := sp1.st.Entries[len(sp1.st.Entries)-1]
	sp1.mu.Unlock()
	replyPlain, _ := sp1.Reply(mainThread, "已拉起新话题回复。", ePlain.ID, nil, false)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if m, _ := getIntegrationMessage(sp1.db, replyPlain.ID, feishuKind); m != nil && m.ExternalID != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// C) Owner @Calico in feedback group before restart (must STILL require @ after restart!).
	if err := fa1.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_b1_fb", "om_r_fb_1", "oc_restart_fb", "", "om_r_fb_root", "omt_r_fb", "ou_allowed_owner", "@_user_1 反馈群重启前查一下", true,
	), sink1); err != nil {
		t.Fatal(err)
	}

	// D) Simulate pre-upgrade legacy DB rows (only in feishu_origins + integration_messages,
	//    zero rows in feishu_group_threads).
	if err := saveFeishuOrigin(sp1.db, FeishuOriginRecord{
		EntryID:   "e_legacy_origin",
		AppID:     "cli_app_v1",
		ChatID:    "oc_restart_grp",
		ChatType:  "group",
		MessageID: "om_legacy_u1",
		RootID:    "om_legacy_root",
		ThreadID:  "omt_legacy_only",
		OpenID:    "ou_allowed_owner",
		CreatedAt: time.Now().Add(-time.Hour).Unix(),
	}); err != nil {
		t.Fatalf("seed legacy feishu_origins: %v", err)
	}
	legacyReplyEntry := &Entry{
		ID:     "e_legacy_bot_reply",
		Role:   "calico",
		Thread: mainThread,
		Text:   "升级前发出的历史卡片回复",
		At:     time.Now().Add(-time.Hour),
		Re:     &Quote{Entry: "e_legacy_origin"},
	}
	sp1.mu.Lock()
	sp1.st.Entries = append(sp1.st.Entries, legacyReplyEntry)
	sp1.changedLocked()
	sp1.mu.Unlock()
	if err := saveIntegrationMessage(sp1.db, IntegrationMessage{
		EntryID:    legacyReplyEntry.ID,
		Kind:       feishuKind,
		ChatID:     "oc_restart_grp",
		ExternalID: "om_legacy_bot_card",
		CreatedAt:  time.Now().Add(-time.Hour).Unix(),
	}); err != nil {
		t.Fatalf("seed legacy integration_messages: %v", err)
	}

	sp1.flush()
	if err := sp1.db.Close(); err != nil {
		t.Fatalf("close boot 1 db: %v", err)
	}

	// ---------------- Boot 2 (same app_id) ----------------
	sp2, fa2, sink2 := newBoot("cli_app_v1")
	t.Cleanup(func() { sp2.db.Close() })

	entryCount2 := func() int {
		sp2.mu.Lock()
		defer sp2.mu.Unlock()
		return len(sp2.st.Entries)
	}
	baseCount := entryCount2()

	// 1) Follow-up without @Calico in omt_r_1 -> allowed via rehydrated feishu_group_threads.
	if err := fa2.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_b2_t1", "om_b2_t1", "oc_restart_grp", "", "om_r_root_1", "omt_r_1", "ou_allowed_owner", "重启后继续聊话题一", false,
	), sink2); err != nil {
		t.Fatal(err)
	}
	if entryCount2() != baseCount+1 {
		t.Fatalf("post-restart follow-up in omt_r_1 should be allowed: got %d want %d", entryCount2(), baseCount+1)
	}

	// 2) Follow-up without @Calico in bot-created thread omt_server_created (carrying ONLY thread_id) -> allowed.
	if err := fa2.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_b2_srv_thread", "om_b2_srv_thread", "oc_restart_grp", "", "", "omt_server_created", "ou_allowed_owner", "重启后在 bot 新建话题里追问", false,
	), sink2); err != nil {
		t.Fatal(err)
	}
	if entryCount2() != baseCount+2 {
		t.Fatalf("post-restart follow-up in server-created thread should be allowed: got %d want %d", entryCount2(), baseCount+2)
	}

	// 3) Direct quote of Calico's pre-restart card without @Calico (parent_id only) -> allowed.
	if err := fa2.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_b2_quote_bot", "om_b2_quote_bot", "oc_restart_grp", botMsgT1, "", "", "ou_allowed_owner", "重启后直接引用你发过的卡片", false,
	), sink2); err != nil {
		t.Fatal(err)
	}
	if entryCount2() != baseCount+3 {
		t.Fatalf("post-restart direct quote of bot message should be allowed: got %d want %d", entryCount2(), baseCount+3)
	}

	// 4) Legacy pre-upgrade feishu_origins thread -> allowed without @Calico.
	if err := fa2.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_b2_legacy_thread", "om_b2_legacy_t", "oc_restart_grp", "", "", "omt_legacy_only", "ou_allowed_owner", "升级前老话题续聊", false,
	), sink2); err != nil {
		t.Fatal(err)
	}
	if entryCount2() != baseCount+4 {
		t.Fatalf("legacy feishu_origins thread should be allowed after restart: got %d want %d", entryCount2(), baseCount+4)
	}

	// 5) Legacy pre-upgrade integration_messages bot card quote -> allowed without @Calico.
	if err := fa2.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_b2_legacy_card", "om_b2_legacy_c", "oc_restart_grp", "om_legacy_bot_card", "", "", "ou_allowed_owner", "引用升级前的卡片", false,
	), sink2); err != nil {
		t.Fatal(err)
	}
	if entryCount2() != baseCount+5 {
		t.Fatalf("legacy integration_messages bot card quote should be allowed after restart: got %d want %d", entryCount2(), baseCount+5)
	}

	// 6) Post-restart negative guards: unfamiliar thread, stranger in participated thread, feedback group owner without @.
	for _, tc := range []struct {
		name string
		ev   *larkim.P2MessageReceiveV1
	}{
		{
			name: "post-restart unfamiliar thread",
			ev:   makeFeishuGroupTextMsg("evt_b2_neg_1", "om_b2_neg_1", "oc_restart_grp", "", "om_unknown_root", "omt_unknown", "ou_allowed_owner", "重启后的陌生话题", false),
		},
		{
			name: "post-restart non-allowlisted in participated thread",
			ev:   makeFeishuGroupTextMsg("evt_b2_neg_2", "om_b2_neg_2", "oc_restart_grp", "", "om_r_root_1", "omt_r_1", "ou_stranger", "重启后非白名单插话", false),
		},
		{
			name: "post-restart allowlisted owner in feedback group without mention",
			ev:   makeFeishuGroupTextMsg("evt_b2_neg_3", "om_b2_neg_3", "oc_restart_fb", "om_r_fb_1", "om_r_fb_root", "omt_r_fb", "ou_allowed_owner", "重启后反馈群无 @ 发言", false),
		},
	} {
		if err := fa2.handleMessageReceive(ctx, tc.ev, sink2); err != nil {
			t.Fatalf("%s: unexpected err: %v", tc.name, err)
		}
		if entryCount2() != baseCount+5 {
			t.Fatalf("%s: must be dropped after restart, count=%d want %d", tc.name, entryCount2(), baseCount+5)
		}
	}

	// 7) Exceeding in-memory LRU cap evicts omt_r_1 from RAM, yet SQLite fallback still allows follow-up & re-warms cache.
	fa2.maxMemoryGroupThreads = 8
	baseTS := time.Now().Add(-10 * time.Minute)
	for i := 0; i < 16; i++ {
		fa2.recordGroupParticipation(fa2.activeCfg, "oc_bulk_grp", fmt.Sprintf("omt_bulk_%d", i), "", "", baseTS.Add(time.Duration(i)*time.Second))
	}
	fa2.mu.RLock()
	inMemBefore := fa2.hasGroupThreadKeyInMemoryLocked("cli_app_v1", "oc_restart_grp", feishuGroupRefThread, "omt_r_1")
	fa2.mu.RUnlock()
	if inMemBefore {
		t.Fatal("expected omt_r_1 to be evicted from in-memory groupThreads cache")
	}
	if err := fa2.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_b2_after_evict", "om_b2_after_evict", "oc_restart_grp", "", "", "omt_r_1", "ou_allowed_owner", "内存淘汰后 SQLite 兜底续聊", false,
	), sink2); err != nil {
		t.Fatal(err)
	}
	if entryCount2() != baseCount+6 {
		t.Fatalf("SQLite fallback after LRU eviction failed: got %d want %d", entryCount2(), baseCount+6)
	}
	fa2.mu.RLock()
	inMemAfter := fa2.hasGroupThreadKeyInMemoryLocked("cli_app_v1", "oc_restart_grp", feishuGroupRefThread, "omt_r_1")
	fa2.mu.RUnlock()
	if !inMemAfter {
		t.Fatal("expected SQLite fallback hit to re-warm in-memory groupThreads cache")
	}

	// 8) Bounded pruning keeps only the requested number of newest rows.
	if _, err := pruneFeishuGroupThreads(sp2.db, 10); err != nil {
		t.Fatalf("pruneFeishuGroupThreads: %v", err)
	}
	var prunedCount int
	if err := sp2.db.QueryRow(`SELECT COUNT(*) FROM feishu_group_threads`).Scan(&prunedCount); err != nil {
		t.Fatalf("count feishu_group_threads: %v", err)
	}
	if prunedCount != 10 {
		t.Fatalf("feishu_group_threads count after prune(10) = %d, want 10", prunedCount)
	}

	// 9) App-ID isolation: switching to a different Feishu app must NOT inherit cli_app_v1 threads or bot messages.
	fa2.mu.Lock()
	fa2.activeCfg.AppID = "cli_app_v2"
	fa2.origins = map[string]feishuRoute{}
	fa2.originOrder = nil
	fa2.groupThreads = map[feishuGroupThreadKey]struct{}{}
	fa2.groupThreadOrder = nil
	fa2.sentCards = map[string]string{}
	fa2.sentCardOrder = nil
	fa2.mu.Unlock()
	fa2.rehydrateOrigins("cli_app_v2")

	for _, tc := range []struct {
		name string
		ev   *larkim.P2MessageReceiveV1
	}{
		{
			name: "different app cannot reuse v1 thread",
			ev:   makeFeishuGroupTextMsg("evt_app2_1", "om_app2_1", "oc_restart_grp", "", "om_r_root_1", "omt_r_1", "ou_allowed_owner", "换应用后同话题无 @", false),
		},
		{
			name: "different app cannot reuse v1 bot message quote",
			ev:   makeFeishuGroupTextMsg("evt_app2_2", "om_app2_2", "oc_restart_grp", botMsgT1, "", "", "ou_allowed_owner", "换应用后引用旧应用卡片", false),
		},
		{
			name: "different app cannot reuse v1 legacy bot card quote",
			ev:   makeFeishuGroupTextMsg("evt_app2_3", "om_app2_3", "oc_restart_grp", "om_legacy_bot_card", "", "", "ou_allowed_owner", "换应用后引用旧应用历史卡片", false),
		},
	} {
		if err := fa2.handleMessageReceive(ctx, tc.ev, sink2); err != nil {
			t.Fatalf("%s: unexpected err: %v", tc.name, err)
		}
		if entryCount2() != baseCount+6 {
			t.Fatalf("%s: cross-app leakage detected, count=%d want %d", tc.name, entryCount2(), baseCount+6)
		}
	}
}

func TestFeishuGroupProactiveBotCardFollowUpWithoutPriorMention(t *testing.T) {
	t.Parallel()
	_, sp, fa, _, sink := setupFeishuTestHarness(t)
	sp.integrations.humanBurst = 50
	ctx := context.Background()

	// Seed an origin pointing to a normal group with no message_id/root_id/thread_id
	// so SendReply posts a top-level card directly into the group (CreateMessage).
	fa.bindEntryOrigin("e_proactive_seed", feishuRoute{
		at:       time.Now(),
		chatID:   "oc_proactive_grp",
		chatType: "group",
		openID:   "ou_allowed_owner",
	})
	receipt, err := fa.SendReply(ctx, &Entry{
		ID:     "e_proactive_card",
		Role:   "calico",
		Thread: mainThread,
		Text:   "定时巡检报告：所有服务均正常。",
		Re:     &Quote{Entry: "e_proactive_seed"},
	}, "")
	if err != nil || receipt.ExternalID == "" {
		t.Fatalf("SendReply proactive group card failed: receipt=%+v err=%v", receipt, err)
	}
	botCardID := receipt.ExternalID

	entryCount := func() int {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		return len(sp.st.Entries)
	}

	// 1) Owner directly quotes the proactive bot card without @Calico -> accepted.
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_pro_1", "om_pro_u1", "oc_proactive_grp", botCardID, botCardID, "", "ou_allowed_owner", "帮我把延迟明细展开看下", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	if entryCount() != 1 {
		t.Fatalf("expected quote of proactive bot card to be accepted, entries=%d", entryCount())
	}

	// 2) Owner replies in the same reply chain (parent_id=om_pro_u1, root_id=botCardID) without @Calico -> accepted.
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_pro_2", "om_pro_u2", "oc_proactive_grp", "om_pro_u1", botCardID, "", "ou_allowed_owner", "重点看 p99", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	if entryCount() != 2 {
		t.Fatalf("expected multi-hop reply rooted at proactive bot card to be accepted, entries=%d", entryCount())
	}

	// 3) Unrelated standalone message in the same group without @Calico -> still dropped.
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_pro_3", "om_pro_u3", "oc_proactive_grp", "", "", "", "ou_allowed_owner", "群里另外一件事", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	if entryCount() != 2 {
		t.Fatalf("standalone message in proactive group must still be dropped, entries=%d", entryCount())
	}
}

func TestFeishuFeedbackThreadFollowUpConfigContract(t *testing.T) {
	t.Parallel()

	// 1) Defaults remain strictly backward-compatible (opt-in false).
	def := parseFeishuConfig(nil)
	if !def.GroupMentionOnly || def.FeedbackThreadFollowUp || !def.InstantChatSync {
		t.Fatalf("unexpected default FeishuConfig: %+v", def)
	}

	// 2) Single canonical key feedback_thread_follow_up; legacy/alias keys are ignored.
	cCanon := parseFeishuConfig(json.RawMessage(`{"app_id":"cli_fb","allow_open_ids":["ou_1"],"feedback_chat_ids":["oc_fb_1"],"feedback_thread_follow_up":true}`))
	if len(cCanon.FeedbackChatIDs) != 1 || cCanon.FeedbackChatIDs[0] != "oc_fb_1" || !cCanon.FeedbackThreadFollowUp {
		t.Fatalf("canonical feedback_thread_follow_up parse failed: %+v", cCanon)
	}
	cAlias1 := parseFeishuConfig(json.RawMessage(`{"feedback_chat_ids":["oc_fb_1"],"thread_follow_up":true}`))
	if cAlias1.FeedbackThreadFollowUp {
		t.Fatalf("dropped alias thread_follow_up must not enable FeedbackThreadFollowUp: %+v", cAlias1)
	}
	cAlias2 := parseFeishuConfig(json.RawMessage(`{"feedback_chat_ids":["oc_fb_1"],"group_thread_follow_up":true}`))
	if cAlias2.FeedbackThreadFollowUp {
		t.Fatalf("old key group_thread_follow_up must not enable FeedbackThreadFollowUp: %+v", cAlias2)
	}

	fa := newFeishuAdapter(nil, nil)
	norm, err := fa.ValidateSave(json.RawMessage(`{"region":"cn","app_id":"cli_fb","allow_open_id":"ou_1","feedback_chat_ids":"oc_fb_1, oc_fb_2","feedback_thread_follow_up":true}`))
	if err != nil {
		t.Fatalf("ValidateSave: %v", err)
	}
	san := fa.SanitizeConfig(IntegrationConfig{Config: norm})
	gotIDs, _ := san["feedback_chat_ids"].([]string)
	if len(gotIDs) != 2 || gotIDs[0] != "oc_fb_1" || gotIDs[1] != "oc_fb_2" || san["feedback_thread_follow_up"] != true {
		t.Fatalf("SanitizeConfig mismatch: %+v", san)
	}
	if _, hasOld := san["group_thread_follow_up"]; hasOld {
		t.Fatalf("SanitizeConfig must not emit old group_thread_follow_up key: %+v", san)
	}

	// 3) Explicit allowlist only: "*" is never treated as a wildcard.
	cStar := FeishuConfig{FeedbackChatIDs: []string{"*"}}
	if fa.isFeedbackChat(cStar, "oc_any_group") {
		t.Fatal("feedback_chat_ids must be an explicit allowlist and never treat '*' as wildcard")
	}
	if !fa.isFeedbackChat(cCanon, "oc_fb_1") || fa.isFeedbackChat(cCanon, "oc_work_group") || fa.isFeedbackChat(cCanon, "") {
		t.Fatal("isFeedbackChat must match only explicit configured chat IDs")
	}
}

func TestFeishuFeedbackThreadFollowUpOptInGuardsAndSelfLoop(t *testing.T) {
	t.Parallel()
	_, sp, fa, _, sink := setupFeishuTestHarness(t)
	sp.integrations.humanBurst = 100
	ctx := context.Background()

	setCfg := func(cfg FeishuConfig) {
		cfgJSON, _ := json.Marshal(cfg)
		rec := IntegrationRecord{Kind: feishuKind, Enabled: true, Config: cfgJSON}
		_ = saveIntegration(sp.db, rec)
		sp.integrations.mu.Lock()
		sp.integrations.records[feishuKind] = rec
		sp.integrations.mu.Unlock()
		fa.mu.Lock()
		fa.activeCfg = cfg
		fa.mu.Unlock()
	}

	counts := func() (entries, triggers int) {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		return len(sp.st.Entries), len(sp.st.Triggers)
	}

	// 1) Opt-in OFF (default) with explicit feedback group: follow-up without @Calico stays blocked.
	cfg := FeishuConfig{
		Region:                 "cn",
		AppID:                  "cli_test_app",
		AllowOpenIDs:           []string{"ou_allowed_owner"},
		FeedbackChatIDs:        []string{"oc_fb_optin"},
		GroupMentionOnly:       true,
		FeedbackThreadFollowUp: false,
		InstantChatSync:        true,
	}
	setCfg(cfg)

	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_opt_at1", "om_opt_1", "oc_fb_optin", "", "om_opt_root1", "omt_opt_1", "ou_colleague_named", "@_user_1 导出失败了", true,
	), sink); err != nil {
		t.Fatal(err)
	}
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_opt_off_f1", "om_opt_2", "oc_fb_optin", "om_opt_1", "om_opt_root1", "omt_opt_1", "ou_colleague_named", "开关关闭时不应触发", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	if e, tr := counts(); e != 0 || tr != 1 {
		t.Fatalf("with feedback_thread_follow_up=false, follow-up must be blocked: entries=%d triggers=%d", e, tr)
	}

	// 2) Turn ON feedback_thread_follow_up=true:
	//    a) Same thread_id follow-up without @Calico -> accepted as read-only feedback (0 entries, +1 trigger).
	cfg.FeedbackThreadFollowUp = true
	setCfg(cfg)

	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_opt_on_f1", "om_opt_3", "oc_fb_optin", "om_opt_1", "om_opt_root1", "omt_opt_1", "ou_colleague_named", "补充下报错截图信息", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	if e, tr := counts(); e != 0 || tr != 2 {
		t.Fatalf("expected thread_id follow-up to trigger read-only feedback: entries=%d triggers=%d", e, tr)
	}

	//    b) Reply chain using root_id (top-level @Calico without thread_id) -> follow-up without @Calico accepted.
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_opt_root_at", "om_opt_chain_root", "oc_fb_optin", "", "", "", "ou_colleague_named", "@_user_1 帮看下灰度指标", true,
	), sink); err != nil {
		t.Fatal(err)
	}
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_opt_root_f1", "om_opt_chain_2", "oc_fb_optin", "om_opt_chain_root", "om_opt_chain_root", "", "ou_colleague_named", "还有一条错误率也飙升了", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	if e, tr := counts(); e != 0 || tr != 4 {
		t.Fatalf("expected root_id follow-up to trigger read-only feedback: entries=%d triggers=%d", e, tr)
	}

	//    c) Bot replies via ReplyFeedbackGroup -> colleague quoting bot reply parent_id without @Calico accepted.
	fbReceipt, err := fa.ReplyFeedbackGroup(ctx, "oc_fb_optin", "om_opt_1", "已定位到原因")
	if err != nil || fbReceipt.ExternalID == "" {
		t.Fatalf("ReplyFeedbackGroup failed: receipt=%+v err=%v", fbReceipt, err)
	}
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_opt_quote_bot", "om_opt_qbot_1", "oc_fb_optin", fbReceipt.ExternalID, "", "", "ou_colleague_named", "什么时候能修好呀", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	if e, tr := counts(); e != 0 || tr != 5 {
		t.Fatalf("expected quoting bot feedback reply without @Calico to trigger read-only feedback: entries=%d triggers=%d", e, tr)
	}

	// 3) Empty-text outbound card must still be recorded in sentCards for self-loop protection,
	//    while lookupOwnQuotedCard still returns ("", false) for empty cached text.
	fa.recordSentCard("om_empty_text_card", "")
	if txt, ok := fa.lookupOwnQuotedCard("om_empty_text_card"); ok || txt != "" {
		t.Fatalf("lookupOwnQuotedCard must ignore empty-text entry, got %q/%v", txt, ok)
	}

	// 4) Permission boundaries & self-loop guards MUST block all of the following (stay at 0 entries, 5 triggers):
	makeCustomSenderMsg := func(eventID, msgID, chatID, parentID, rootID, threadID, senderType, openID, text string) *larkim.P2MessageReceiveV1 {
		ev := makeFeishuGroupTextMsg(eventID, msgID, chatID, parentID, rootID, threadID, openID, text, false)
		ev.Event.Sender.SenderType = strPtr(senderType)
		return ev
	}
	blocked := []struct {
		name string
		ev   *larkim.P2MessageReceiveV1
	}{
		{
			name: "standalone message in feedback group without mention",
			ev:   makeFeishuGroupTextMsg("evt_blk_standalone", "om_blk_1", "oc_fb_optin", "", "", "", "ou_colleague_named", "群里闲聊午饭", false),
		},
		{
			name: "unrelated thread in feedback group without mention",
			ev:   makeFeishuGroupTextMsg("evt_blk_other_thread", "om_blk_2", "oc_fb_optin", "", "om_other_root", "omt_unseen", "ou_colleague_named", "另一个无关话题", false),
		},
		{
			name: "non-feedback group with spoofed participated thread_id",
			ev:   makeFeishuGroupTextMsg("evt_blk_non_fb_chat", "om_blk_3", "oc_not_in_allowlist", "", "om_opt_root1", "omt_opt_1", "ou_colleague_named", "未授权群伪造同话题", false),
		},
		{
			name: "self-loop guard: sender_type=bot in participated thread",
			ev:   makeCustomSenderMsg("evt_blk_bot_type", "om_blk_4", "oc_fb_optin", "om_opt_1", "om_opt_root1", "omt_opt_1", "bot", "ou_other_bot", "bot echo"),
		},
		{
			name: "self-loop guard: sender_type=app in participated thread",
			ev:   makeCustomSenderMsg("evt_blk_app_type", "om_blk_5", "oc_fb_optin", "om_opt_1", "om_opt_root1", "omt_opt_1", "app", "ou_other_app", "app echo"),
		},
		{
			name: "self-loop guard: sender open_id equals botOpenID",
			ev:   makeCustomSenderMsg("evt_blk_bot_oid", "om_blk_6", "oc_fb_optin", "om_opt_1", "om_opt_root1", "omt_opt_1", "user", "ou_bot_calico", "own open_id echo"),
		},
		{
			name: "self-loop guard: echoed own outbound message_id",
			ev:   makeCustomSenderMsg("evt_blk_own_mid", fbReceipt.ExternalID, "oc_fb_optin", "om_opt_1", "om_opt_root1", "omt_opt_1", "user", "ou_colleague_named", "echoed outbound msg"),
		},
		{
			name: "self-loop guard: echoed empty-text outbound card message_id",
			ev:   makeCustomSenderMsg("evt_blk_empty_card", "om_empty_text_card", "oc_fb_optin", "om_opt_1", "om_opt_root1", "omt_opt_1", "user", "ou_colleague_named", "echoed empty card"),
		},
		{
			name: "empty sender open_id without mention in participated thread",
			ev:   makeCustomSenderMsg("evt_blk_empty_oid", "om_blk_8", "oc_fb_optin", "om_opt_1", "om_opt_root1", "omt_opt_1", "user", "", "anonymous follow-up"),
		},
	}
	for _, tc := range blocked {
		if err := fa.handleMessageReceive(ctx, tc.ev, sink); err != nil {
			t.Fatalf("%s: unexpected err: %v", tc.name, err)
		}
		if e, tr := counts(); e != 0 || tr != 5 {
			t.Fatalf("%s: must be dropped, got entries=%d triggers=%d", tc.name, e, tr)
		}
	}

	// 5) Normal owner work group (not in feedback_chat_ids) keeps SQLite feishu_group_threads persistence intact.
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_work_at", "om_work_1", "oc_owner_work_grp", "", "om_work_root", "omt_work_1", "ou_allowed_owner", "@_user_1 帮我跑下回归", true,
	), sink); err != nil {
		t.Fatal(err)
	}
	if ok, err := hasFeishuGroupThread(sp.db, "cli_test_app", "oc_owner_work_grp", feishuGroupRefThread, "omt_work_1"); err != nil || !ok {
		t.Fatalf("normal owner work group must persist to SQLite feishu_group_threads: ok=%v err=%v", ok, err)
	}
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_work_f1", "om_work_2", "oc_owner_work_grp", "om_work_1", "om_work_root", "omt_work_1", "ou_allowed_owner", "再补跑一遍 race", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	if e, tr := counts(); e != 2 || tr != 7 {
		t.Fatalf("normal owner work group follow-up mismatch: entries=%d(want 2) triggers=%d(want 7)", e, tr)
	}
}

func TestFeishuFeedbackThreadFollowUpCrossRoleIsolation(t *testing.T) {
	t.Parallel()
	_, sp, fa, _, sink := setupFeishuTestHarness(t)
	sp.integrations.humanBurst = 50
	ctx := context.Background()

	cfg := FeishuConfig{
		Region:                 "cn",
		AppID:                  "cli_test_app",
		AllowOpenIDs:           []string{"ou_allowed_owner"},
		FeedbackChatIDs:        []string{"oc_fb_iso"},
		GroupMentionOnly:       true,
		FeedbackThreadFollowUp: true,
		InstantChatSync:        true,
	}
	cfgJSON, _ := json.Marshal(cfg)
	rec := IntegrationRecord{Kind: feishuKind, Enabled: true, Config: cfgJSON}
	_ = saveIntegration(sp.db, rec)
	sp.integrations.mu.Lock()
	sp.integrations.records[feishuKind] = rec
	sp.integrations.mu.Unlock()
	fa.mu.Lock()
	fa.activeCfg = cfg
	fa.mu.Unlock()

	counts := func() (entries, triggers int) {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		return len(sp.st.Entries), len(sp.st.Triggers)
	}

	// 1) Non-allowlisted stranger @Calico in feedback thread omt_stranger -> read-only feedback trigger.
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_iso_s1", "om_iso_s1", "oc_fb_iso", "", "om_iso_s_root", "omt_stranger", "ou_colleague_named", "@_user_1 导出报 500", true,
	), sink); err != nil {
		t.Fatal(err)
	}
	fbReceipt, err := fa.ReplyFeedbackGroup(ctx, "oc_fb_iso", "om_iso_s1", "已收到，排查中")
	if err != nil || fbReceipt.ExternalID == "" {
		t.Fatalf("ReplyFeedbackGroup failed: receipt=%+v err=%v", fbReceipt, err)
	}
	if e, tr := counts(); e != 0 || tr != 1 {
		t.Fatalf("expected 0 entries and 1 trigger, got entries=%d triggers=%d", e, tr)
	}

	// 2) Allowlisted owner casually replies in the stranger-initiated thread WITHOUT @Calico
	//    (either in-thread or quoting Calico's feedback reply) -> MUST NOT enter EmitHuman or send Card 2.0.
	for _, tc := range []struct {
		name string
		ev   *larkim.P2MessageReceiveV1
	}{
		{
			name: "owner casual reply in stranger feedback thread without mention",
			ev:   makeFeishuGroupTextMsg("evt_iso_owner_leak1", "om_iso_ol1", "oc_fb_iso", "om_iso_s1", "om_iso_s_root", "omt_stranger", "ou_allowed_owner", "好的我跟群友同步下", false),
		},
		{
			name: "owner quoting bot feedback reply without mention",
			ev:   makeFeishuGroupTextMsg("evt_iso_owner_leak2", "om_iso_ol2", "oc_fb_iso", fbReceipt.ExternalID, "om_iso_s_root", "omt_stranger", "ou_allowed_owner", "辛苦啦", false),
		},
	} {
		if err := fa.handleMessageReceive(ctx, tc.ev, sink); err != nil {
			t.Fatalf("%s: unexpected err: %v", tc.name, err)
		}
		if e, tr := counts(); e != 0 || tr != 1 {
			t.Fatalf("%s: cross-role privilege leak! got entries=%d(want 0) triggers=%d(want 1)", tc.name, e, tr)
		}
	}

	// 3) Allowlisted owner explicitly @Calico in feedback thread omt_owner -> enters EmitHuman,
	//    but must NOT write to feedbackThreads or unlock mention-free follow-up for either role.
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_iso_owner_at", "om_iso_o1", "oc_fb_iso", "", "om_iso_o_root", "omt_owner", "ou_allowed_owner", "@_user_1 帮我查下版本号", true,
	), sink); err != nil {
		t.Fatal(err)
	}
	if e, tr := counts(); e != 1 || tr != 2 {
		t.Fatalf("expected owner @Calico in feedback group to enter EmitHuman: entries=%d triggers=%d", e, tr)
	}
	// Owner follow-up without @Calico in omt_owner -> still strictly blocked.
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_iso_owner_f", "om_iso_o2", "oc_fb_iso", "om_iso_o1", "om_iso_o_root", "omt_owner", "ou_allowed_owner", "我再跟群友确认下", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	// Stranger follow-up without @Calico in owner-initiated omt_owner -> still strictly blocked.
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_iso_stranger_in_owner", "om_iso_s2", "oc_fb_iso", "om_iso_o1", "om_iso_o_root", "omt_owner", "ou_colleague_named", "顺便也帮我查下", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	if e, tr := counts(); e != 1 || tr != 2 {
		t.Fatalf("owner feedback thread must stay isolated and mention-only: entries=%d(want 1) triggers=%d(want 2)", e, tr)
	}

	// 4) Stranger follow-up without @Calico in omt_stranger still works as read-only feedback (0 new entries, +1 trigger).
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_iso_s3", "om_iso_s3", "oc_fb_iso", "om_iso_s1", "om_iso_s_root", "omt_stranger", "ou_colleague_named", "我把复现步骤贴一下", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	if e, tr := counts(); e != 1 || tr != 3 {
		t.Fatalf("stranger follow-up in feedback thread should remain read-only feedback: entries=%d(want 1) triggers=%d(want 3)", e, tr)
	}
}

func TestFeishuFeedbackThreadFollowUpAppSwitchedIsolation(t *testing.T) {
	t.Parallel()
	_, _, fa, _, sink := setupFeishuTestHarness(t)

	cfgOld := FeishuConfig{
		Region:                 "cn",
		AppID:                  "cli_app_old",
		AllowOpenIDs:           []string{"ou_allowed_owner"},
		FeedbackChatIDs:        []string{"oc_fb_switch"},
		GroupMentionOnly:       true,
		FeedbackThreadFollowUp: true,
		InstantChatSync:        true,
	}
	fa.mu.Lock()
	fa.activeCfg = cfgOld
	fa.mu.Unlock()
	fa.maxMemoryFeedbackThread = 3

	// Record threads under old app AND under empty appID (which previously could leak across apps).
	now := fa.now()
	fa.recordFeedbackThreadParticipation(cfgOld, "oc_fb_switch", "omt_old_1", "om_old_root", "", now)
	fa.mu.Lock()
	fa.rememberFeedbackThreadLocked("", "oc_fb_switch", feishuGroupRefThread, "omt_empty_app", now, 3, fa.activeFeedbackThreadTTL())
	fa.mu.Unlock()

	if !fa.allowFeedbackThreadFollowUp(cfgOld, "oc_fb_switch", "omt_old_1", "", "") {
		t.Fatal("expected omt_old_1 active before app switch")
	}
	if !fa.allowFeedbackThreadFollowUp(cfgOld, "oc_fb_switch", "omt_empty_app", "", "") {
		t.Fatal("expected omt_empty_app active before app switch")
	}

	// Trigger real appSwitched path inside FeishuAdapter.Run() using an already-canceled context.
	cfgNew := cfgOld
	cfgNew.AppID = "cli_app_new"
	cfgNewJSON, err := json.Marshal(cfgNew)
	if err != nil {
		t.Fatalf("marshal cfgNew: %v", err)
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = fa.Run(canceledCtx, IntegrationConfig{
		Kind:    feishuKind,
		Enabled: true,
		Config:  cfgNewJSON,
		Secrets: map[string]string{"app_secret": "sec_new_app"},
	}, sink)

	fa.mu.RLock()
	mapLen := len(fa.feedbackThreads)
	orderLen := len(fa.feedbackThreadOrder)
	fa.mu.RUnlock()
	if mapLen != 0 || orderLen != 0 {
		t.Fatalf("appSwitched must clear feedbackThreads/feedbackThreadOrder, got mapLen=%d orderLen=%d", mapLen, orderLen)
	}
	if fa.allowFeedbackThreadFollowUp(cfgNew, "oc_fb_switch", "omt_old_1", "", "") {
		t.Fatal("new app must not inherit old app feedback thread")
	}
	if fa.allowFeedbackThreadFollowUp(cfgNew, "oc_fb_switch", "omt_empty_app", "", "") {
		t.Fatal("new app must not inherit empty-appID stale feedback thread")
	}
}

func TestFeishuFeedbackThreadFollowUpNonSlidingTTLAndTrueLRU(t *testing.T) {
	t.Parallel()
	_, sp, fa, _, sink := setupFeishuTestHarness(t)
	sp.integrations.humanBurst = 100
	ctx := context.Background()

	var clockMu sync.Mutex
	curTime := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	fa.nowFn = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curTime
	}
	advanceClock := func(d time.Duration) {
		clockMu.Lock()
		curTime = curTime.Add(d)
		clockMu.Unlock()
	}
	fa.feedbackThreadTTL = 10 * time.Minute

	cfg := FeishuConfig{
		Region:                 "cn",
		AppID:                  "cli_test_app",
		AllowOpenIDs:           []string{"ou_allowed_owner"},
		FeedbackChatIDs:        []string{"oc_fb_ttl"},
		GroupMentionOnly:       true,
		FeedbackThreadFollowUp: true,
		InstantChatSync:        true,
	}
	cfgJSON, _ := json.Marshal(cfg)
	rec := IntegrationRecord{Kind: feishuKind, Enabled: true, Config: cfgJSON}
	_ = saveIntegration(sp.db, rec)
	sp.integrations.mu.Lock()
	sp.integrations.records[feishuKind] = rec
	sp.integrations.mu.Unlock()
	fa.mu.Lock()
	fa.activeCfg = cfg
	fa.mu.Unlock()

	triggers := func() int {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		return len(sp.st.Triggers)
	}

	// --- Part 1: Non-sliding TTL ---
	// T = 0m: explicit @Calico starts 10m TTL window (expires at T = 10m).
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_ns_at0", "om_ns_0", "oc_fb_ttl", "", "om_ns_root", "omt_ns_1", "ou_colleague_named", "@_user_1 反馈一个问题", true,
	), sink); err != nil {
		t.Fatal(err)
	}
	if triggers() != 1 {
		t.Fatalf("T=0m @Calico expected triggers=1, got %d", triggers())
	}

	// T = 6m: mention-free follow-up succeeds, but MUST NOT slide TTL to T = 16m.
	advanceClock(6 * time.Minute)
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_ns_f1", "om_ns_1", "oc_fb_ttl", "om_ns_0", "om_ns_root", "omt_ns_1", "ou_colleague_named", "补充细节", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	if triggers() != 2 {
		t.Fatalf("T=6m follow-up expected triggers=2, got %d", triggers())
	}

	// T = 11m (> T0+10m, < T6+10m): MUST be dropped because T=6m follow-up did not refresh TTL.
	advanceClock(5 * time.Minute)
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_ns_f2_exp", "om_ns_2", "oc_fb_ttl", "om_ns_1", "om_ns_root", "omt_ns_1", "ou_colleague_named", "不应滑窗续期", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	if triggers() != 2 {
		t.Fatalf("T=11m follow-up must expire under non-sliding TTL, got triggers=%d", triggers())
	}

	// T = 12m: explicit @Calico refreshes TTL (new expiry T = 22m).
	advanceClock(1 * time.Minute)
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_ns_at12", "om_ns_3", "oc_fb_ttl", "om_ns_1", "om_ns_root", "omt_ns_1", "ou_colleague_named", "@_user_1 再次提醒", true,
	), sink); err != nil {
		t.Fatal(err)
	}
	if triggers() != 3 {
		t.Fatalf("T=12m explicit @Calico expected triggers=3, got %d", triggers())
	}

	// T = 18m: follow-up succeeds (still within T=22m).
	advanceClock(6 * time.Minute)
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_ns_f18", "om_ns_4", "oc_fb_ttl", "om_ns_3", "om_ns_root", "omt_ns_1", "ou_colleague_named", "日志也发出来了", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	if triggers() != 4 {
		t.Fatalf("T=18m follow-up expected triggers=4, got %d", triggers())
	}

	// T = 20m: bot reply via ReplyFeedbackGroup refreshes TTL (new expiry T = 30m).
	advanceClock(2 * time.Minute)
	fbReceipt, err := fa.ReplyFeedbackGroup(ctx, "oc_fb_ttl", "om_ns_3", "已修复，请回归验证")
	if err != nil || fbReceipt.ExternalID == "" {
		t.Fatalf("ReplyFeedbackGroup failed: receipt=%+v err=%v", fbReceipt, err)
	}

	// T = 28m (> T12+10m, < T20+10m): quoting bot reply passes thanks to bot-reply TTL refresh.
	advanceClock(8 * time.Minute)
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_ns_f28", "om_ns_5", "oc_fb_ttl", fbReceipt.ExternalID, "", "", "ou_colleague_named", "验证通过啦", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	if triggers() != 5 {
		t.Fatalf("T=28m follow-up after bot reply refresh expected triggers=5, got %d", triggers())
	}

	// T = 31m (> T20+10m): expired again (T=28m follow-up did not slide TTL).
	advanceClock(3 * time.Minute)
	if err := fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
		"evt_ns_f31_exp", "om_ns_6", "oc_fb_ttl", fbReceipt.ExternalID, "", "", "ou_colleague_named", "已超时不应再触发", false,
	), sink); err != nil {
		t.Fatal(err)
	}
	if triggers() != 5 {
		t.Fatalf("T=31m follow-up must expire, got triggers=%d", triggers())
	}

	// --- Part 2: True LRU promotion (read-hit without sliding TTL + write-refresh) ---
	fa.mu.Lock()
	fa.feedbackThreads = map[feishuGroupThreadKey]time.Time{}
	fa.feedbackThreadOrder = nil
	fa.mu.Unlock()
	fa.maxMemoryFeedbackThread = 3

	// Record 0 (T=40m), 1 (T=41m), 2 (T=42m). Order: [0, 1, 2].
	advanceClock(9 * time.Minute) // T = 40m
	fa.recordFeedbackThreadParticipation(cfg, "oc_fb_ttl", "omt_lru_0", "", "", fa.now())
	advanceClock(1 * time.Minute) // T = 41m
	fa.recordFeedbackThreadParticipation(cfg, "oc_fb_ttl", "omt_lru_1", "", "", fa.now())
	advanceClock(1 * time.Minute) // T = 42m
	fa.recordFeedbackThreadParticipation(cfg, "oc_fb_ttl", "omt_lru_2", "", "", fa.now())

	// T = 45m: read-hit on omt_lru_0 promotes it to MRU [1, 2, 0] WITHOUT refreshing its T=40m timestamp.
	advanceClock(3 * time.Minute) // T = 45m
	if !fa.allowFeedbackThreadFollowUp(cfg, "oc_fb_ttl", "omt_lru_0", "", "") {
		t.Fatal("expected omt_lru_0 hit at T=45m")
	}

	// T = 46m: inserting omt_lru_3 must evict omt_lru_1 (LRU), keeping omt_lru_0 alive!
	advanceClock(1 * time.Minute) // T = 46m
	fa.recordFeedbackThreadParticipation(cfg, "oc_fb_ttl", "omt_lru_3", "", "", fa.now())
	if fa.allowFeedbackThreadFollowUp(cfg, "oc_fb_ttl", "omt_lru_1", "", "") {
		t.Fatal("omt_lru_1 should have been evicted as LRU after omt_lru_0 was promoted")
	}
	if !fa.allowFeedbackThreadFollowUp(cfg, "oc_fb_ttl", "omt_lru_0", "", "") {
		t.Fatal("promoted omt_lru_0 should survive eviction of omt_lru_1")
	}

	// T = 51m (> 40m+10m, < 45m+10m): omt_lru_0 must STILL expire on its original T=40m timestamp!
	advanceClock(5 * time.Minute) // T = 51m
	if fa.allowFeedbackThreadFollowUp(cfg, "oc_fb_ttl", "omt_lru_0", "", "") {
		t.Fatal("read-hit LRU promotion must NOT refresh TTL timestamp of omt_lru_0")
	}
	if !fa.allowFeedbackThreadFollowUp(cfg, "oc_fb_ttl", "omt_lru_2", "", "") || !fa.allowFeedbackThreadFollowUp(cfg, "oc_fb_ttl", "omt_lru_3", "", "") {
		t.Fatal("omt_lru_2 and omt_lru_3 should still be unexpired at T=51m")
	}

	// Write-time LRU promotion: insert omt_lru_4 (prunes expired 0 -> [2, 3, 4]),
	// re-record omt_lru_2 (promotes 2 -> [3, 4, 2]), then insert omt_lru_5 -> evicts 3, keeps 2.
	fa.recordFeedbackThreadParticipation(cfg, "oc_fb_ttl", "omt_lru_4", "", "", fa.now())
	fa.recordFeedbackThreadParticipation(cfg, "oc_fb_ttl", "omt_lru_2", "", "", fa.now())
	fa.recordFeedbackThreadParticipation(cfg, "oc_fb_ttl", "omt_lru_5", "", "", fa.now())
	if fa.allowFeedbackThreadFollowUp(cfg, "oc_fb_ttl", "omt_lru_3", "", "") {
		t.Fatal("omt_lru_3 should have been evicted after write-time LRU promotion of omt_lru_2")
	}
	if !fa.allowFeedbackThreadFollowUp(cfg, "oc_fb_ttl", "omt_lru_2", "", "") ||
		!fa.allowFeedbackThreadFollowUp(cfg, "oc_fb_ttl", "omt_lru_4", "", "") ||
		!fa.allowFeedbackThreadFollowUp(cfg, "oc_fb_ttl", "omt_lru_5", "", "") {
		t.Fatal("omt_lru_2, omt_lru_4, and omt_lru_5 must remain active")
	}
	fa.mu.RLock()
	mapLen := len(fa.feedbackThreads)
	orderLen := len(fa.feedbackThreadOrder)
	fa.mu.RUnlock()
	if mapLen != 3 || orderLen != 3 {
		t.Fatalf("LRU invariants broken: mapLen=%d orderLen=%d want 3/3", mapLen, orderLen)
	}
}

func TestFeishuFeedbackThreadFollowUpConcurrentRace(t *testing.T) {
	t.Parallel()
	_, sp, fa, _, sink := setupFeishuTestHarness(t)
	sp.integrations.humanBurst = 500
	ctx := context.Background()

	var clockMu sync.Mutex
	curTime := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	fa.nowFn = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curTime
	}
	fa.feedbackThreadTTL = 5 * time.Minute
	fa.maxMemoryFeedbackThread = 16

	cfg := FeishuConfig{
		Region:                 "cn",
		AppID:                  "cli_race_app",
		AllowOpenIDs:           []string{"ou_allowed_owner"},
		FeedbackChatIDs:        []string{"oc_fb_race"},
		GroupMentionOnly:       true,
		FeedbackThreadFollowUp: true,
		InstantChatSync:        true,
	}
	cfgJSON, _ := json.Marshal(cfg)
	rec := IntegrationRecord{Kind: feishuKind, Enabled: true, Config: cfgJSON}
	_ = saveIntegration(sp.db, rec)
	sp.integrations.mu.Lock()
	sp.integrations.records[feishuKind] = rec
	sp.integrations.mu.Unlock()
	fa.mu.Lock()
	fa.activeCfg = cfg
	fa.mu.Unlock()

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				tid := fmt.Sprintf("omt_race_%d", (id*7+i)%24)
				rid := fmt.Sprintf("om_root_%d", (id*7+i)%24)
				switch i % 4 {
				case 0:
					fa.recordFeedbackThreadParticipation(cfg, "oc_fb_race", tid, rid, fmt.Sprintf("om_bot_%d_%d", id, i), fa.now())
				case 1:
					_ = fa.allowFeedbackThreadFollowUp(cfg, "oc_fb_race", tid, rid, "")
				case 2:
					fa.recordSentCard(fmt.Sprintf("om_sent_%d_%d", id, i), "")
					_ = fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
						fmt.Sprintf("evt_rc_%d_%d", id, i),
						fmt.Sprintf("om_rc_%d_%d", id, i),
						"oc_fb_race", rid, rid, tid, "ou_colleague_named", "并发跟进", i%8 == 0,
					), sink)
				case 3:
					clockMu.Lock()
					curTime = curTime.Add(5 * time.Second)
					clockMu.Unlock()
					_ = fa.handleMessageReceive(ctx, makeFeishuGroupTextMsg(
						fmt.Sprintf("evt_rc_own_%d_%d", id, i),
						fmt.Sprintf("om_rc_own_%d_%d", id, i),
						"oc_fb_race", rid, rid, tid, "ou_allowed_owner", "owner 并发插话", false,
					), sink)
				}
			}
		}(g)
	}
	wg.Wait()

	fa.mu.RLock()
	mapLen := len(fa.feedbackThreads)
	orderLen := len(fa.feedbackThreadOrder)
	fa.mu.RUnlock()
	if mapLen > 16 || orderLen > 16 || mapLen != orderLen {
		t.Fatalf("concurrent LRU invariant violated: mapLen=%d orderLen=%d (cap 16)", mapLen, orderLen)
	}
	sp.mu.Lock()
	entries := len(sp.st.Entries)
	sp.mu.Unlock()
	if entries != 0 {
		t.Fatalf("concurrent owner unmentioned replies in feedback group must never enter EmitHuman, got entries=%d", entries)
	}
}
