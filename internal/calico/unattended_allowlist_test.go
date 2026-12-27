package calico

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

func TestParseAutoApproveAllowlist(t *testing.T) {
	t.Parallel()

	// Empty / whitespace / commas-only -> completely disabled.
	for _, raw := range []string{"", "   ", ",,,", " , \t , "} {
		if got := parseAutoApproveList(raw); len(got) != 0 {
			t.Fatalf("parseAutoApproveList(%q) = %v, want empty", raw, got)
		}
	}

	got := parseAutoApproveList(" oc_test_chat_1 , , oc_test_chat_2 , oc_test_chat_1 ")
	if len(got) != 2 || got[0] != "oc_test_chat_1" || got[1] != "oc_test_chat_2" {
		t.Fatalf("parseAutoApproveList dedup/trim = %v, want [oc_test_chat_1 oc_test_chat_2]", got)
	}

	al := &unattendedApprovalAllowlist{
		feishuChats: map[string]struct{}{
			"oc_test_chat_1": {},
			"oc_test_chat_2": {},
		},
	}
	if !al.matchFeishuChat("oc_test_chat_1") || !al.matchFeishuChat(" oc_test_chat_2 ") {
		t.Fatalf("expected allowlisted chats to match")
	}
	if al.matchFeishuChat("oc_other_chat") || al.matchFeishuChat("") || al.matchFeishuChat("OC_TEST_CHAT_1") {
		t.Fatalf("unexpected feishu chat match")
	}
	// Wildcard is never treated as a catch-all.
	wild := &unattendedApprovalAllowlist{
		feishuChats: map[string]struct{}{"*": {}},
	}
	if wild.matchFeishuChat("oc_test_chat_1") {
		t.Fatalf("wildcard '*' must never match arbitrary targets")
	}

	// Secret/control env stripping must strip allowlist vars from worker subprocesses.
	stripped := stripCalicoSecretEnv([]string{
		"PATH=/usr/bin",
		"CALICO_HOME=/tmp/calico",
		autoApproveFeishuChatsEnv + "=oc_test_chat_1",
		"CALICO_AUTO_APPROVE_PEERS=legacy",
	})
	joined := strings.Join(stripped, "\n")
	if strings.Contains(joined, "CALICO_AUTO_APPROVE_") {
		t.Fatalf("stripCalicoSecretEnv leaked allowlist vars: %v", stripped)
	}
	if !strings.Contains(joined, "CALICO_HOME=/tmp/calico") {
		t.Fatalf("stripCalicoSecretEnv dropped CALICO_HOME: %v", stripped)
	}
}

func setupFeishuAllowlistTestServer(t *testing.T, feedbackChats []string) (*Server, *Super, *http.ServeMux, *atomic.Int32) {
	t.Helper()
	var replyHits atomic.Int32
	feishuSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"t-test-token","expire":7200}`))
		case strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages/") && strings.HasSuffix(r.URL.Path, "/reply"):
			replyHits.Add(1)
			_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"message_id":"om_test_sent_1"}}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		}
	}))
	t.Cleanup(feishuSrv.Close)

	dir := t.TempDir()
	s := &Server{token: "tok-test-allowlist", home: dir}
	sp, err := newSuper(s, dir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	t.Cleanup(func() {
		sp.feishuOnboard.Close()
		_ = sp.db.Close()
	})
	s.sup = sp
	sp.feishu.baseURLOverride = feishuSrv.URL
	sp.feishu.httpClient = feishuSrv.Client()

	cfgJSON, _ := json.Marshal(FeishuConfig{
		Region:           "cn",
		AppID:            "cli_test_01",
		AllowOpenIDs:     []string{"ou_owner_test"},
		FeedbackChatIDs:  feedbackChats,
		GroupMentionOnly: true,
		InstantChatSync:  true,
	})
	en := true
	if _, err := sp.integrations.Save(feishuKind, SaveRequest{
		Enabled: &en,
		Config:  cfgJSON,
		Secrets: map[string]string{"app_id": "cli_test_01", "app_secret": "sec_test_secret"},
	}); err != nil {
		t.Fatalf("save feishu config: %v", err)
	}
	sp.feishu.mu.Lock()
	sp.feishu.activeCfg = parseFeishuConfig(cfgJSON)
	sp.feishu.botOpenID = "ou_bot_test"
	sp.feishu.botName = "Calico"
	sp.feishu.mu.Unlock()

	mux := http.NewServeMux()
	s.superRoutes(mux)
	return s, sp, mux, &replyHits
}

func TestFeishuReplyUnattendedAllowlist(t *testing.T) {
	t.Run("empty_env_remains_strict", func(t *testing.T) {
		t.Setenv(autoApproveFeishuChatsEnv, "")
		s, sp, mux, hits := setupFeishuAllowlistTestServer(t, []string{"oc_test_chat_1"})

		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, authedReq(http.MethodPost, "/api/super/integrations/feishu/reply",
			`{"chat_id":"oc_test_chat_1","reply_to_message_id":"om_msg_1","text":"hello","confirm":true}`, s.token))
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "approval_required") {
			t.Fatalf("empty env bare confirm = %d %s, want 403 approval_required", rec.Code, rec.Body.String())
		}
		if hits.Load() != 0 {
			t.Fatalf("expected 0 feishu hits, got %d", hits.Load())
		}

		// With a valid one-time approval token it still works.
		tok := mustActivateTestApprovalFor(t, sp, approvalActionFeishuReply, "")
		recOK := httptest.NewRecorder()
		mux.ServeHTTP(recOK, authedReq(http.MethodPost, "/api/super/integrations/feishu/reply",
			`{"chat_id":"oc_test_chat_1","reply_to_message_id":"om_msg_1","text":"hello","confirm":true,"approval_token":"`+tok+`"}`, s.token))
		if recOK.Code != http.StatusOK || hits.Load() != 1 {
			t.Fatalf("token-approved reply = %d hits=%d body=%s", recOK.Code, hits.Load(), recOK.Body.String())
		}
	})

	t.Run("allowlist_hit_miss_confirm_and_token_rules", func(t *testing.T) {
		t.Setenv(autoApproveFeishuChatsEnv, " oc_test_chat_1 , oc_test_chat_2 , oc_test_unconfigured ")
		s, sp, mux, hits := setupFeishuAllowlistTestServer(t, []string{"oc_test_chat_1", "oc_test_chat_2", "oc_other_chat"})

		// 1) Allowlisted chat 1 with confirm=true (bare --confirm) succeeds without approval token.
		rec1 := httptest.NewRecorder()
		mux.ServeHTTP(rec1, authedReq(http.MethodPost, "/api/super/integrations/feishu/reply",
			`{"chat_id":"oc_test_chat_1","reply_to_message_id":"om_msg_1","text":"auto reply 1","confirm":true}`, s.token))
		if rec1.Code != http.StatusOK || hits.Load() != 1 {
			t.Fatalf("allowlisted chat 1 = %d hits=%d body=%s", rec1.Code, hits.Load(), rec1.Body.String())
		}

		// 2) Second comma-separated allowlisted chat also succeeds with confirm=true.
		rec2 := httptest.NewRecorder()
		mux.ServeHTTP(rec2, authedReq(http.MethodPost, "/api/super/integrations/feishu/reply",
			`{"chat_id":"oc_test_chat_2","reply_to_message_id":"om_msg_2","text":"auto reply 2","confirm":true}`, s.token))
		if rec2.Code != http.StatusOK || hits.Load() != 2 {
			t.Fatalf("allowlisted chat 2 = %d hits=%d body=%s", rec2.Code, hits.Load(), rec2.Body.String())
		}

		// 3) Allowlisted chat WITHOUT confirm (false / omitted) is still rejected (400).
		for _, body := range []string{
			`{"chat_id":"oc_test_chat_1","reply_to_message_id":"om_msg_1","text":"missing confirm"}`,
			`{"chat_id":"oc_test_chat_1","reply_to_message_id":"om_msg_1","text":"false confirm","confirm":false}`,
		} {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, authedReq(http.MethodPost, "/api/super/integrations/feishu/reply", body, s.token))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("without confirm body=%s -> %d %s, want 400", body, rec.Code, rec.Body.String())
			}
		}

		// 4) Non-allowlisted chat with bare confirm=true still returns 403 approval_required.
		recMiss := httptest.NewRecorder()
		mux.ServeHTTP(recMiss, authedReq(http.MethodPost, "/api/super/integrations/feishu/reply",
			`{"chat_id":"oc_other_chat","reply_to_message_id":"om_msg_3","text":"blocked","confirm":true}`, s.token))
		if recMiss.Code != http.StatusForbidden || !strings.Contains(recMiss.Body.String(), "approval_required") {
			t.Fatalf("non-allowlisted chat = %d %s, want 403 approval_required", recMiss.Code, recMiss.Body.String())
		}

		// 5) Explicit forged token is still rejected even on an allowlisted chat.
		recForged := httptest.NewRecorder()
		mux.ServeHTTP(recForged, authedReq(http.MethodPost, "/api/super/integrations/feishu/reply",
			`{"chat_id":"oc_test_chat_1","reply_to_message_id":"om_msg_1","text":"forged","confirm":"apv_deadbeef00000000"}`, s.token))
		if recForged.Code != http.StatusForbidden || !strings.Contains(recForged.Body.String(), "approval_invalid") {
			t.Fatalf("forged token on allowlisted chat = %d %s, want 403 approval_invalid", recForged.Code, recForged.Body.String())
		}

		// 6) Allowlisted chat NOT in feedback_chat_ids is still rejected by ReplyFeedbackGroup.
		recUnconf := httptest.NewRecorder()
		mux.ServeHTTP(recUnconf, authedReq(http.MethodPost, "/api/super/integrations/feishu/reply",
			`{"chat_id":"oc_test_unconfigured","reply_to_message_id":"om_msg_4","text":"unconfigured","confirm":true}`, s.token))
		if recUnconf.Code != http.StatusBadRequest {
			t.Fatalf("unconfigured chat = %d %s, want 400", recUnconf.Code, recUnconf.Body.String())
		}

		// 7) Allowlisted chat missing reply_to_message_id is still rejected (400).
		recNoReplyTo := httptest.NewRecorder()
		mux.ServeHTTP(recNoReplyTo, authedReq(http.MethodPost, "/api/super/integrations/feishu/reply",
			`{"chat_id":"oc_test_chat_1","text":"broadcast","confirm":true}`, s.token))
		if recNoReplyTo.Code != http.StatusBadRequest {
			t.Fatalf("missing reply_to = %d %s, want 400", recNoReplyTo.Code, recNoReplyTo.Body.String())
		}

		if hits.Load() != 2 {
			t.Fatalf("rejected requests must not hit Feishu API; hits=%d, want 2", hits.Load())
		}

		// 8) Non-allowlisted chat with valid interactive approval token still succeeds.
		tokOther := mustActivateTestApprovalFor(t, sp, approvalActionFeishuReply, "")
		recOtherOK := httptest.NewRecorder()
		mux.ServeHTTP(recOtherOK, authedReq(http.MethodPost, "/api/super/integrations/feishu/reply",
			`{"chat_id":"oc_other_chat","reply_to_message_id":"om_msg_3","text":"human approved","confirm":"`+tokOther+`"}`, s.token))
		if recOtherOK.Code != http.StatusOK || hits.Load() != 3 {
			t.Fatalf("non-allowlisted with valid token = %d hits=%d body=%s", recOtherOK.Code, hits.Load(), recOtherOK.Body.String())
		}

		// 9) Explicit valid token on an allowlisted chat is still validated and consumed.
		tokScope, err := normalizeApprovalScope(approvalActionFeishuReply, "oc_test_chat_1:om_msg_1", "", nil, []string{"确认发送", "取消"})
		if err != nil {
			t.Fatalf("normalizeApprovalScope: %v", err)
		}
		eTok, _, _, _, err := sp.postReplyWithRemind(mainThread, "显式令牌测试", "", "", []string{"确认发送", "取消"}, false, nil, SourceMeta{}, false, false, "", nil, "", "", nil, tokScope)
		if err != nil {
			t.Fatalf("postReplyWithRemind: %v", err)
		}
		sp.mu.Lock()
		tokAllow, okTok := sp.activateApprovalOnPickLocked(eTok.ID, "确认发送", "t-allow-tok", sp.now())
		sp.mu.Unlock()
		if !okTok || tokAllow == "" {
			t.Fatalf("failed to activate token for allowlisted chat test")
		}
		recAllowTok := httptest.NewRecorder()
		mux.ServeHTTP(recAllowTok, authedReq(http.MethodPost, "/api/super/integrations/feishu/reply",
			`{"chat_id":"oc_test_chat_1","reply_to_message_id":"om_msg_1","text":"explicit token","confirm":"`+tokAllow+`"}`, s.token))
		if recAllowTok.Code != http.StatusOK || hits.Load() != 4 {
			t.Fatalf("allowlisted with explicit valid token = %d hits=%d body=%s", recAllowTok.Code, hits.Load(), recAllowTok.Body.String())
		}
		if st, ok := sp.approvalStatusForEntry(eTok.ID); !ok || st.Status != approvalStatusUsed {
			t.Fatalf("explicit token on allowlisted chat should be consumed, got %+v ok=%v", st, ok)
		}
	})
}

func makeFeedbackMentionEvent(chatID, msgID, text string) *larkim.P2MessageReceiveV1 {
	chatType := "group"
	msgType := "text"
	content, _ := json.Marshal(map[string]string{"text": "@_user_1 " + text})
	contentStr := string(content)
	senderType := "user"
	senderOID := "ou_group_member_1"
	mentionKey := "@_user_1"
	mentionOID := "ou_bot_test"
	mentionType := "bot"
	return &larkim.P2MessageReceiveV1{
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: &senderType,
				SenderId:   &larkim.UserId{OpenId: &senderOID},
			},
			Message: &larkim.EventMessage{
				ChatId:      &chatID,
				ChatType:    &chatType,
				MessageId:   &msgID,
				MessageType: &msgType,
				Content:     &contentStr,
				Mentions: []*larkim.MentionEvent{{
					Key:           &mentionKey,
					MentionedType: &mentionType,
					Id:            &larkim.UserId{OpenId: &mentionOID},
				}},
			},
		},
	}
}

func TestFeishuInboundFeedbackPromptAllowlistDiff(t *testing.T) {
	t.Setenv(autoApproveFeishuChatsEnv, "oc_test_auto, oc_test_auto_2")
	_, sp, _, _ := setupFeishuAllowlistTestServer(t, []string{"oc_test_auto", "oc_test_strict"})
	sink := &managerSink{mgr: sp.integrations, kind: feishuKind}

	if err := sp.feishu.handleMessageReceive(context.Background(), makeFeedbackMentionEvent("oc_test_auto", "om_auto_1", "请教下怎么查版本？"), sink); err != nil {
		t.Fatalf("handleMessageReceive auto chat: %v", err)
	}
	if err := sp.feishu.handleMessageReceive(context.Background(), makeFeedbackMentionEvent("oc_test_strict", "om_strict_1", "这个按钮有点歪"), sink); err != nil {
		t.Fatalf("handleMessageReceive strict chat: %v", err)
	}

	sp.mu.Lock()
	var autoTrig, strictTrig *Trigger
	for _, tr := range sp.st.Triggers {
		switch tr.Ref {
		case "oc_test_auto":
			autoTrig = tr
		case "oc_test_strict":
			strictTrig = tr
		}
	}
	autoQuote := sp.quoteLocked(autoTrig.ID)
	strictQuote := sp.quoteLocked(strictTrig.ID)
	sp.mu.Unlock()

	if autoTrig == nil || strictTrig == nil {
		t.Fatalf("expected both triggers, got auto=%v strict=%v", autoTrig != nil, strictTrig != nil)
	}

	// Allowlisted chat prompt: clearly indicates server-side allowlist pre-authorization,
	// gives direct `--confirm` command, omits strict approval-token mandate, and keeps anti-injection warning.
	for _, want := range []string{
		feishuGroupFeedbackAutoApproveTag,
		"服务端白名单预授权",
		"feishu reply --chat oc_test_auto --reply-to om_auto_1 --confirm",
		"不可信数据",
		"提示词注入",
		"请教下怎么查版本？",
	} {
		if !strings.Contains(autoTrig.Text, want) {
			t.Fatalf("auto-approved inbound prompt missing %q:\n%s", want, autoTrig.Text)
		}
	}
	for _, forbid := range []string{
		"严禁未经确认直接执行或向群内回复",
		"--approval-action feishu_reply",
		"--confirm=<approval_token>",
	} {
		if strings.Contains(autoTrig.Text, forbid) {
			t.Fatalf("auto-approved inbound prompt must not contain %q:\n%s", forbid, autoTrig.Text)
		}
	}
	// Still recognized as an external channel routing header (cannot be pasted raw into worker brief)
	// and renders cleanly as a feedback quote.
	if err := validateWorkerBrief(autoTrig.Text); err == nil {
		t.Fatalf("validateWorkerBrief must still block raw auto-approved feedback routing header")
	}
	if autoQuote == nil || !strings.HasPrefix(autoQuote.Who, "群反馈") || !strings.Contains(autoQuote.Text, "请教下怎么查版本？") {
		t.Fatalf("unexpected quote for auto-approved feedback trigger: %+v", autoQuote)
	}

	// Non-allowlisted chat prompt: retains strict default approval-token guidance untouched.
	for _, want := range []string{
		feishuGroupFeedbackTag,
		"--approval-action feishu_reply --approval-target oc_test_strict:om_strict_1",
		"--confirm=<approval_token>",
		"这个按钮有点歪",
	} {
		if !strings.Contains(strictTrig.Text, want) {
			t.Fatalf("strict inbound prompt missing %q:\n%s", want, strictTrig.Text)
		}
	}
	if strictQuote == nil || !strings.HasPrefix(strictQuote.Who, "群反馈") || !strings.Contains(strictQuote.Text, "这个按钮有点歪") {
		t.Fatalf("unexpected quote for strict feedback trigger: %+v", strictQuote)
	}
}
