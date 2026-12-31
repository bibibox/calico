package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/bibibox/calico/internal/gitforge"
)

func TestFeishuFeedbackControlledReplyGuardrailsAndSuccess(t *testing.T) {
	t.Parallel()
	var replyHits atomic.Int32
	var capMu sync.Mutex
	var gotPath, gotMsgType, gotRawContent, gotContentText string

	feishuSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"t-test-token","expire":7200}`))
		case strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages/") && strings.HasSuffix(r.URL.Path, "/reply"):
			replyHits.Add(1)
			raw, _ := io.ReadAll(r.Body)
			var reqBody struct {
				MsgType string `json:"msg_type"`
				Content string `json:"content"`
			}
			_ = json.Unmarshal(raw, &reqBody)
			var inner struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal([]byte(reqBody.Content), &inner)
			capMu.Lock()
			gotPath = r.URL.Path
			gotMsgType = reqBody.MsgType
			gotRawContent = reqBody.Content
			gotContentText = inner.Text
			capMu.Unlock()
			_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"message_id":"om_reply_sent_99"}}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		}
	}))
	defer feishuSrv.Close()

	dir := t.TempDir()
	s := &Server{token: "tok-routea", home: dir}
	sp, err := newSuper(s, dir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	defer func() {
		sp.feishuOnboard.Close()
		sp.db.Close()
	}()
	s.sup = sp
	sp.feishu.baseURLOverride = feishuSrv.URL
	sp.feishu.httpClient = feishuSrv.Client()

	cfgJSON, _ := json.Marshal(FeishuConfig{
		Region:           "cn",
		AppID:            "cli_routea_01",
		AllowOpenIDs:     []string{"ou_owner_01"},
		FeedbackChatIDs:  []string{"oc_feedback_01", "oc_feedback_02"},
		GroupMentionOnly: true,
		InstantChatSync:  true,
	})
	en := true
	if _, err := sp.integrations.Save(feishuKind, SaveRequest{
		Enabled: &en,
		Config:  cfgJSON,
		Secrets: map[string]string{"app_id": "cli_routea_01", "app_secret": "sec_routea_secret"},
	}); err != nil {
		t.Fatalf("save feishu config: %v", err)
	}

	// Simulate an inbound read-only feedback group @mention and verify event carries
	// message_id + controlled reply guidance without recording group route.
	sp.feishu.mu.Lock()
	sp.feishu.activeCfg = parseFeishuConfig(cfgJSON)
	sp.feishu.botOpenID = "ou_bot_01"
	sp.feishu.botName = "Calico"
	sp.feishu.mu.Unlock()

	chatID := "oc_feedback_01"
	chatType := "group"
	msgID := "om_colleague_msg_42"
	msgType := "text"
	content := `{"text":"@_user_1 线上搜索有偶发慢查询，帮忙看下"}`
	senderType := "user"
	senderOID := "ou_colleague_99"
	mentionKey := "@_user_1"
	mentionOID := "ou_bot_01"
	mentionType := "bot"
	ev := &larkim.P2MessageReceiveV1{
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
				Content:     &content,
				Mentions: []*larkim.MentionEvent{{
					Key:           &mentionKey,
					MentionedType: &mentionType,
					Id:            &larkim.UserId{OpenId: &mentionOID},
				}},
			},
		},
	}
	if err := sp.feishu.handleMessageReceive(context.Background(), ev, &managerSink{mgr: sp.integrations, kind: feishuKind}); err != nil {
		t.Fatalf("handleMessageReceive feedback: %v", err)
	}

	sp.mu.Lock()
	var fbTrigger *Trigger
	for _, tr := range sp.st.Triggers {
		if strings.Contains(tr.Text, feishuGroupFeedbackTag) {
			fbTrigger = tr
		}
	}
	sp.mu.Unlock()
	if fbTrigger == nil {
		t.Fatalf("expected feedback trigger in store")
	}
	for _, want := range []string{"群 ID：oc_feedback_01", "消息 ID：om_colleague_msg_42", "calico feishu reply --chat oc_feedback_01 --reply-to om_colleague_msg_42 --confirm"} {
		if !strings.Contains(fbTrigger.Text, want) {
			t.Fatalf("feedback trigger missing %q:\n%s", want, fbTrigger.Text)
		}
	}
	if strings.Contains(fbTrigger.Text, senderOID) || strings.Contains(fbTrigger.From, senderOID) {
		t.Fatalf("feedback trigger leaked raw open_id %q: from=%q text=%s", senderOID, fbTrigger.From, fbTrigger.Text)
	}
	sp.mu.Lock()
	entryCount := len(sp.st.Entries)
	sp.mu.Unlock()
	if entryCount != 0 {
		t.Fatalf("read-only feedback must not create chat entries, got %d", entryCount)
	}
	if replyHits.Load() != 0 {
		t.Fatalf("read-only feedback event must NEVER auto-reply, hits=%d", replyHits.Load())
	}

	mux := http.NewServeMux()
	s.superRoutes(mux)

	// 1. Unauthenticated -> 401.
	recUnauth := httptest.NewRecorder()
	mux.ServeHTTP(recUnauth, authedReq(http.MethodPost, "/api/super/integrations/feishu/reply", `{"chat_id":"oc_feedback_01","reply_to_message_id":"om_colleague_msg_42","text":"收到","confirm":true}`, ""))
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth status=%d, want 401", recUnauth.Code)
	}

	// 2. Guardrail rejections: missing confirm, missing reply_to, non-feedback chat, cross-chat mismatch.
	for _, tc := range []struct {
		name string
		body string
	}{
		{"missing_confirm", `{"chat_id":"oc_feedback_01","reply_to_message_id":"om_colleague_msg_42","text":"已定位"}`},
		{"missing_reply_to", `{"chat_id":"oc_feedback_01","text":"广播消息","confirm":true,"approval_token":"` + mustActivateTestApprovalFor(t, sp, approvalActionFeishuReply, "") + `"}`},
		{"non_feedback_chat", `{"chat_id":"oc_random_group_99","reply_to_message_id":"om_any_1","text":"已定位","confirm":true,"approval_token":"` + mustActivateTestApprovalFor(t, sp, approvalActionFeishuReply, "") + `"}`},
		{"cross_chat_mismatch", `{"chat_id":"oc_feedback_02","reply_to_message_id":"om_colleague_msg_42","text":"串群测试","confirm":true,"approval_token":"` + mustActivateTestApprovalFor(t, sp, approvalActionFeishuReply, "") + `"}`},
		{"empty_text", `{"chat_id":"oc_feedback_01","reply_to_message_id":"om_colleague_msg_42","text":"   ","confirm":true,"approval_token":"` + mustActivateTestApprovalFor(t, sp, approvalActionFeishuReply, "") + `"}`},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, authedReq(http.MethodPost, "/api/super/integrations/feishu/reply", tc.body, s.token))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status=%d, want 400 (body=%s)", tc.name, rec.Code, rec.Body.String())
		}
	}
	if replyHits.Load() != 0 {
		t.Fatalf("rejected requests must not hit Feishu API, hits=%d", replyHits.Load())
	}

	// 3. Confirmed valid reply succeeds and sends clean text quote-reply without mutating routing.
	recOK := httptest.NewRecorder()
	mux.ServeHTTP(recOK, authedReq(http.MethodPost, "/api/super/integrations/feishu/reply", `{"chat_id":"oc_feedback_01","reply_to_message_id":"om_colleague_msg_42","text":"已排查：索引缺少联合排序键，修复 PR 已提。","confirm":true,"approval_token":"`+mustActivateTestApprovalFor(t, sp, approvalActionFeishuReply, "")+`"}`, s.token))
	if recOK.Code != http.StatusOK {
		t.Fatalf("confirmed reply status=%d body=%s", recOK.Code, recOK.Body.String())
	}
	if replyHits.Load() != 1 {
		t.Fatalf("replyHits=%d, want 1", replyHits.Load())
	}
	capMu.Lock()
	pathSnap, msgTypeSnap, rawContentSnap, contentTextSnap := gotPath, gotMsgType, gotRawContent, gotContentText
	capMu.Unlock()
	if pathSnap != "/open-apis/im/v1/messages/om_colleague_msg_42/reply" {
		t.Fatalf("gotPath=%q", pathSnap)
	}
	wantText := `<at user_id="ou_colleague_99"></at> 已排查：索引缺少联合排序键，修复 PR 已提。`
	if msgTypeSnap != "text" || contentTextSnap != wantText {
		t.Fatalf("unexpected sent payload: type=%q text=%q want=%q", msgTypeSnap, contentTextSnap, wantText)
	}
	if strings.Contains(rawContentSnap, `\u003c`) || strings.Contains(rawContentSnap, `\u003e`) {
		t.Fatalf("reply content JSON must not escape HTML angle brackets: %s", rawContentSnap)
	}
	if !strings.Contains(rawContentSnap, `<at user_id=\"ou_colleague_99\"></at> `) {
		t.Fatalf("reply content JSON missing literal <at> tag: %s", rawContentSnap)
	}
	var resp struct {
		OK               bool   `json:"ok"`
		ChatID           string `json:"chat_id"`
		ReplyToMessageID string `json:"reply_to_message_id"`
		MessageID        string `json:"message_id"`
	}
	if err := json.Unmarshal(recOK.Body.Bytes(), &resp); err != nil || !resp.OK || resp.MessageID != "om_reply_sent_99" || resp.ChatID != "oc_feedback_01" {
		t.Fatalf("unexpected response: %s", recOK.Body.String())
	}
	sp.feishu.mu.RLock()
	lastChat := sp.feishu.lastInbound.chatID
	lastP2P := sp.feishu.lastP2P.chatID
	cachedSent := sp.feishu.sentCards["om_reply_sent_99"]
	sp.feishu.mu.RUnlock()
	if lastChat != "" || lastP2P != "" {
		t.Fatalf("confirmed feedback reply must not pollute routing: lastInbound=%q lastP2P=%q", lastChat, lastP2P)
	}
	if cachedSent != "已排查：索引缺少联合排序键，修复 PR 已提。" || strings.Contains(cachedSent, senderOID) {
		t.Fatalf("sentCards must store clean reply text without raw open_id, got %q", cachedSent)
	}
}

func TestFeishuFeedbackReplyAutoMention(t *testing.T) {
	t.Parallel()
	var capMu sync.Mutex
	var lastMsgType, lastRawContent, lastText string
	var seq atomic.Int32

	feishuSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"t-test-token","expire":7200}`))
		case r.URL.Path == "/open-apis/contact/v3/users/ou_colleague_named":
			_, _ = w.Write([]byte(`{"code":0,"data":{"user":{"name":"林同学"}}}`))
		case strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages/") && strings.HasSuffix(r.URL.Path, "/reply"):
			raw, _ := io.ReadAll(r.Body)
			var reqBody struct {
				MsgType string `json:"msg_type"`
				Content string `json:"content"`
			}
			_ = json.Unmarshal(raw, &reqBody)
			var inner struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal([]byte(reqBody.Content), &inner)
			capMu.Lock()
			lastMsgType = reqBody.MsgType
			lastRawContent = reqBody.Content
			lastText = inner.Text
			capMu.Unlock()
			id := "om_reply_auto_" + string(rune('a'+seq.Add(1)))
			_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"message_id":"` + id + `"}}`))
		default:
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		}
	}))
	defer feishuSrv.Close()

	dir := t.TempDir()
	s := &Server{token: "tok-mention", home: dir}
	sp, err := newSuper(s, dir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	defer func() {
		sp.feishuOnboard.Close()
		sp.db.Close()
	}()
	s.sup = sp
	sp.feishu.baseURLOverride = feishuSrv.URL
	sp.feishu.httpClient = feishuSrv.Client()

	cfgJSON, _ := json.Marshal(FeishuConfig{
		Region:           "cn",
		AppID:            "cli_mention_01",
		AllowOpenIDs:     []string{"ou_owner_01"},
		FeedbackChatIDs:  []string{"oc_feedback_at"},
		GroupMentionOnly: true,
		InstantChatSync:  true,
	})
	en := true
	if _, err := sp.integrations.Save(feishuKind, SaveRequest{
		Enabled: &en,
		Config:  cfgJSON,
		Secrets: map[string]string{"app_id": "cli_mention_01", "app_secret": "sec_mention_secret"},
	}); err != nil {
		t.Fatalf("save feishu config: %v", err)
	}
	sp.feishu.mu.Lock()
	sp.feishu.activeCfg = parseFeishuConfig(cfgJSON)
	sp.feishu.activeClient = sp.feishu.newSDKClient("cli_mention_01", "sec_mention_secret", "cn")
	sp.feishu.botOpenID = "ou_bot_01"
	sp.feishu.botName = "Calico"
	sp.feishu.mu.Unlock()

	chatID := "oc_feedback_at"
	chatType := "group"
	msgID := "om_named_1"
	msgType := "text"
	content := `{"text":"@_user_1 如何开启暗色主题？"}`
	senderType := "user"
	senderOID := "ou_colleague_named"
	mentionKey := "@_user_1"
	mentionOID := "ou_bot_01"
	mentionType := "bot"
	ev := &larkim.P2MessageReceiveV1{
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
				Content:     &content,
				Mentions: []*larkim.MentionEvent{{
					Key:           &mentionKey,
					MentionedType: &mentionType,
					Id:            &larkim.UserId{OpenId: &mentionOID},
				}},
			},
		},
	}
	if err := sp.feishu.handleMessageReceive(context.Background(), ev, &managerSink{mgr: sp.integrations, kind: feishuKind}); err != nil {
		t.Fatalf("handleMessageReceive: %v", err)
	}

	// Verify redaction boundary: triggers and entries never contain raw open_id.
	sp.mu.Lock()
	if len(sp.st.Entries) != 0 {
		sp.mu.Unlock()
		t.Fatalf("expected 0 entries for feedback group, got %d", len(sp.st.Entries))
	}
	var trig *Trigger
	for _, tr := range sp.st.Triggers {
		if strings.Contains(tr.Text, feishuGroupFeedbackTag) {
			trig = tr
		}
	}
	sp.mu.Unlock()
	if trig == nil {
		t.Fatalf("expected feedback trigger")
	}
	if !strings.Contains(trig.Text, "林同学 ("+maskIdentifier(senderOID)+")") {
		t.Fatalf("expected masked sender label in trigger:\n%s", trig.Text)
	}
	if strings.Contains(trig.Text, senderOID) || strings.Contains(trig.From, senderOID) {
		t.Fatalf("trigger leaked raw open_id %q: from=%q text=%s", senderOID, trig.From, trig.Text)
	}

	mux := http.NewServeMux()
	s.superRoutes(mux)

	postReply := func(t *testing.T, payload string) (string, string, string) {
		t.Helper()
		var m map[string]any
		if err := json.Unmarshal([]byte(payload), &m); err != nil {
			t.Fatalf("unmarshal payload: %v", err)
		}
		m["approval_token"] = mustActivateTestApprovalFor(t, sp, approvalActionFeishuReply, "")
		rawPayload, _ := json.Marshal(m)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, authedReq(http.MethodPost, "/api/super/integrations/feishu/reply", string(rawPayload), s.token))
		if rec.Code != http.StatusOK {
			t.Fatalf("reply status=%d body=%s", rec.Code, rec.Body.String())
		}
		capMu.Lock()
		defer capMu.Unlock()
		return lastMsgType, lastRawContent, lastText
	}

	// 1. Named sender auto-prefixes <at user_id="ou_colleague_named">林同学</at> without HTML escaping.
	mt, rawJSON, txt := postReply(t, `{"chat_id":"oc_feedback_at","reply_to_message_id":"om_named_1","text":"在右上角外观设置里即可切换暗色主题。","confirm":true}`)
	wantNamed := `<at user_id="ou_colleague_named">林同学</at> 在右上角外观设置里即可切换暗色主题。`
	if mt != "text" || txt != wantNamed {
		t.Fatalf("named mention mismatch: type=%q text=%q want=%q", mt, txt, wantNamed)
	}
	if strings.Contains(rawJSON, `\u003c`) || strings.Contains(rawJSON, `\u003e`) {
		t.Fatalf("JSON escaped angle brackets: %s", rawJSON)
	}
	if !strings.Contains(rawJSON, `<at user_id=\"ou_colleague_named\">林同学</at> `) {
		t.Fatalf("raw content JSON missing literal mention tag: %s", rawJSON)
	}

	// 2. Existing <at user_id=...> is NOT duplicated (both leading and mid-text).
	_, rawDup1, txtDup1 := postReply(t, `{"chat_id":"oc_feedback_at","reply_to_message_id":"om_named_1","text":"<at user_id=\"ou_colleague_named\">林同学</at> 已收到。","confirm":true}`)
	if txtDup1 != `<at user_id="ou_colleague_named">林同学</at> 已收到。` || strings.Count(txtDup1, "<at user_id=") != 1 {
		t.Fatalf("duplicate leading mention: %q", txtDup1)
	}
	if strings.Contains(rawDup1, `\u003c`) || strings.Contains(rawDup1, `\u003e`) {
		t.Fatalf("existing <at> JSON escaped angle brackets: %s", rawDup1)
	}
	_, _, txtDup2 := postReply(t, `{"chat_id":"oc_feedback_at","reply_to_message_id":"om_named_1","text":"请同步 <at user_id=\"ou_other_88\">王同学</at> 确认。","confirm":true}`)
	if txtDup2 != `请同步 <at user_id="ou_other_88">王同学</at> 确认。` || strings.Count(txtDup2, "<at user_id=") != 1 {
		t.Fatalf("duplicate mid-text mention: %q", txtDup2)
	}

	// 3. Explicit no_mention=true suppresses auto-mention.
	_, rawNoMention, txtNoMention := postReply(t, `{"chat_id":"oc_feedback_at","reply_to_message_id":"om_named_1","text":"收到，已记录。","confirm":true,"no_mention":true}`)
	if txtNoMention != "收到，已记录。" || strings.Contains(rawNoMention, "<at") {
		t.Fatalf("no_mention should suppress <at>: text=%q raw=%s", txtNoMention, rawNoMention)
	}

	// 4. Missing feedbackMsgChats record when OpenAPI returns empty degrades safely without blocking.
	_, rawMissing, txtMissing := postReply(t, `{"chat_id":"oc_feedback_at","reply_to_message_id":"om_unknown_after_restart","text":"重启后仍可回群。","confirm":true}`)
	if txtMissing != "重启后仍可回群。" || strings.Contains(rawMissing, "<at") {
		t.Fatalf("missing meta should degrade cleanly: text=%q raw=%s", txtMissing, rawMissing)
	}

	// 5. Empty or unsafe open_id degrades safely without emitting <at> or blocking reply.
	badOpenIDs := []string{
		"",
		"   ",
		"all",
		"oc_chat_not_open_id",
		"ou_",
		`ou_bad><script>alert(1)</script>`,
		`ou_bad" attr="x`,
		"ou_bad\nnewline",
	}
	for i, badID := range badOpenIDs {
		mid := "om_bad_oid_" + string(rune('0'+i))
		sp.feishu.recordFeedbackMessage(mid, "oc_feedback_at", badID, "某同学")
		_, rawBad, txtBad := postReply(t, `{"chat_id":"oc_feedback_at","reply_to_message_id":"`+mid+`","text":"安全降级正文。","confirm":true}`)
		if txtBad != "安全降级正文。" || strings.Contains(rawBad, "<at") {
			t.Fatalf("bad open_id %q must degrade cleanly: text=%q raw=%s", badID, txtBad, rawBad)
		}
	}

	// 6. Adversarial senderName with tag characters is sanitized to prevent tag breakout.
	sp.feishu.recordFeedbackMessage("om_evil_name", "oc_feedback_at", "ou_colleague_named", "林</at><at user_id=\"all\">\n同学")
	_, rawEvil, txtEvil := postReply(t, `{"chat_id":"oc_feedback_at","reply_to_message_id":"om_evil_name","text":"已处理。","confirm":true}`)
	if strings.Count(txtEvil, "<at") != 1 || strings.Count(txtEvil, "</at>") != 1 || strings.Contains(txtEvil, "\n") {
		t.Fatalf("adversarial senderName not sanitized safely: text=%q raw=%s", txtEvil, rawEvil)
	}
	if !strings.HasPrefix(txtEvil, `<at user_id="ou_colleague_named">`) || !strings.HasSuffix(txtEvil, `</at> 已处理。`) {
		t.Fatalf("unexpected sanitized mention output: %q", txtEvil)
	}
}

func TestFeishuFeedbackReplySelfGuardAndRestartRecovery(t *testing.T) {
	t.Parallel()

	type mockMsgResp struct {
		status int
		body   string
	}
	var (
		mockMu         sync.Mutex
		msgResponses   = map[string]mockMsgResp{}
		getMsgCounts   = map[string]int{}
		contactHits    atomic.Int32
		replyHits      atomic.Int32
		replySeq       atomic.Int32
		lastReplyPath  string
		lastRawContent string
		lastReplyText  string
	)
	setMsg := func(msgID string, status int, body string) {
		mockMu.Lock()
		msgResponses[msgID] = mockMsgResp{status: status, body: body}
		mockMu.Unlock()
	}
	getCount := func(msgID string) int {
		mockMu.Lock()
		defer mockMu.Unlock()
		return getMsgCounts[msgID]
	}

	feishuSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"t-guard-token","expire":7200}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/open-apis/contact/v3/users/"):
			contactHits.Add(1)
			uid := strings.TrimPrefix(r.URL.Path, "/open-apis/contact/v3/users/")
			if uid == "ou_human_after_restart" {
				_, _ = w.Write([]byte(`{"code":0,"data":{"user":{"name":"陈同学"}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages/") && strings.HasSuffix(r.URL.Path, "/reply"):
			replyHits.Add(1)
			raw, _ := io.ReadAll(r.Body)
			var reqBody struct {
				MsgType string `json:"msg_type"`
				Content string `json:"content"`
			}
			_ = json.Unmarshal(raw, &reqBody)
			var inner struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal([]byte(reqBody.Content), &inner)
			id := fmt.Sprintf("om_bot_sent_%d", replySeq.Add(1))
			mockMu.Lock()
			lastReplyPath = r.URL.Path
			lastRawContent = reqBody.Content
			lastReplyText = inner.Text
			mockMu.Unlock()
			_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"message_id":"` + id + `","chat_id":"oc_feedback_01"}}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages/"):
			mid := strings.TrimPrefix(r.URL.Path, "/open-apis/im/v1/messages/")
			mockMu.Lock()
			getMsgCounts[mid]++
			resp, ok := msgResponses[mid]
			mockMu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"code":230011,"msg":"message not found"}`))
				return
			}
			if resp.status > 0 {
				w.WriteHeader(resp.status)
			}
			_, _ = w.Write([]byte(resp.body))
		default:
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		}
	}))
	defer feishuSrv.Close()

	dir := t.TempDir()
	s := &Server{token: "tok-guard", home: dir}
	sp, err := newSuper(s, dir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	defer func() {
		sp.feishuOnboard.Close()
		_ = sp.db.Close()
	}()
	s.sup = sp
	sp.feishu.baseURLOverride = feishuSrv.URL
	sp.feishu.httpClient = feishuSrv.Client()

	cfg := FeishuConfig{
		Region:           "cn",
		AppID:            "cli_guard_01",
		AllowOpenIDs:     []string{"ou_owner_01"},
		FeedbackChatIDs:  []string{"oc_feedback_01", "oc_feedback_02"},
		GroupMentionOnly: true,
		InstantChatSync:  true,
	}
	cfgJSON, _ := json.Marshal(cfg)
	en := true
	if _, err := sp.integrations.Save(feishuKind, SaveRequest{
		Enabled: &en,
		Config:  cfgJSON,
		Secrets: map[string]string{"app_id": "cli_guard_01", "app_secret": "sec_guard_secret"},
	}); err != nil {
		t.Fatalf("save feishu config: %v", err)
	}
	sp.feishu.mu.Lock()
	sp.feishu.activeCfg = cfg
	sp.feishu.activeClient = sp.feishu.newSDKClient("cli_guard_01", "sec_guard_secret", "cn")
	sp.feishu.botOpenID = "ou_bot_guard"
	sp.feishu.botName = "Calico"
	sp.feishu.mu.Unlock()

	mux := http.NewServeMux()
	s.superRoutes(mux)

	postWithScopedToken := func(t *testing.T, chatID, replyTo, text string, noMention bool) (*httptest.ResponseRecorder, string) {
		t.Helper()
		scope, err := normalizeApprovalScope(approvalActionFeishuReply, chatID+":"+replyTo, "", nil, []string{"确认发送", "取消"})
		if err != nil {
			t.Fatalf("normalizeApprovalScope: %v", err)
		}
		e, _, _, _, err := sp.postReplyWithRemind(mainThread, "回群草稿", "", "", []string{"确认发送", "取消"}, false, nil, SourceMeta{}, false, false, "", nil, "", "", nil, scope)
		if err != nil {
			t.Fatalf("postReplyWithRemind: %v", err)
		}
		sp.mu.Lock()
		tok, ok := sp.activateApprovalOnPickLocked(e.ID, "确认发送", "t_pick_guard", sp.now())
		sp.mu.Unlock()
		if !ok || tok == "" {
			t.Fatalf("failed to activate approval token")
		}
		payload, _ := json.Marshal(map[string]any{
			"chat_id":             chatID,
			"reply_to_message_id": replyTo,
			"text":                text,
			"confirm":             tok,
			"no_mention":          noMention,
		})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, authedReq(http.MethodPost, "/api/super/integrations/feishu/reply", string(payload), s.token))
		return rec, e.ID
	}

	// (a) Replying to an in-memory known bot own message must be rejected locally
	//     without hitting Feishu GET/reply APIs or consuming the approval token.
	sp.feishu.recordFeedbackMessage("om_user_seed", "oc_feedback_01", "ou_seed_user", "张同学")
	recSeed, seedEntryID := postWithScopedToken(t, "oc_feedback_01", "om_user_seed", "已收到排查中", false)
	if recSeed.Code != http.StatusOK || replyHits.Load() != 1 {
		t.Fatalf("seed reply failed: code=%d hits=%d body=%s", recSeed.Code, replyHits.Load(), recSeed.Body.String())
	}
	if st, _ := sp.approvalStatusForEntry(seedEntryID); st.Status != approvalStatusUsed {
		t.Fatalf("seed reply should consume approval token, got %+v", st)
	}
	var seedResp struct {
		MessageID string `json:"message_id"`
	}
	_ = json.Unmarshal(recSeed.Body.Bytes(), &seedResp)
	if seedResp.MessageID != "om_bot_sent_1" {
		t.Fatalf("unexpected seed sent message_id: %q", seedResp.MessageID)
	}

	// Also seed an empty-text sentCards entry and a feedbackThreads-only bot message.
	sp.feishu.recordSentCard("om_bot_empty_card", "")
	sp.feishu.recordFeedbackThreadParticipation(cfg, "oc_feedback_01", "omt_fb_1", "om_user_seed", "om_bot_thread_only", sp.feishu.now())

	for _, ownMsgID := range []string{"om_bot_sent_1", "om_bot_empty_card", "om_bot_thread_only"} {
		recSelf, entryID := postWithScopedToken(t, "oc_feedback_01", ownMsgID, "不应回复自己", false)
		if recSelf.Code != http.StatusBadRequest || !strings.Contains(recSelf.Body.String(), "机器人自身") {
			t.Fatalf("self-reply %s must be rejected with 400: code=%d body=%s", ownMsgID, recSelf.Code, recSelf.Body.String())
		}
		if getCount(ownMsgID) != 0 {
			t.Fatalf("in-memory own message %s must be rejected before OpenAPI GET, got %d GETs", ownMsgID, getCount(ownMsgID))
		}
		if st, _ := sp.approvalStatusForEntry(entryID); st.Status != approvalStatusActive {
			t.Fatalf("rejected self-reply %s must not consume approval token, got %+v", ownMsgID, st)
		}
	}
	if replyHits.Load() != 1 {
		t.Fatalf("rejected self-replies must not call Feishu reply API, hits=%d", replyHits.Load())
	}

	// Simulate Hub restart: clear all in-memory Feishu caches and botOpenID.
	simulateRestart := func(clearBotOpenID bool) {
		sp.feishu.mu.Lock()
		sp.feishu.feedbackMsgChats = map[string]feishuFeedbackMsgMeta{}
		sp.feishu.feedbackMsgOrder = nil
		sp.feishu.sentCards = map[string]string{}
		sp.feishu.sentCardOrder = nil
		sp.feishu.feedbackThreads = map[feishuGroupThreadKey]time.Time{}
		sp.feishu.feedbackThreadOrder = nil
		sp.feishu.senderNames = map[string]feishuSenderCache{}
		if clearBotOpenID {
			sp.feishu.botOpenID = ""
		} else {
			sp.feishu.botOpenID = "ou_bot_guard"
		}
		sp.feishu.mu.Unlock()
	}

	// (b) After restart (feedbackMsgChats & sentCards empty), OpenAPI fallback detects
	//     bot/app messages (sender_type == "app"/"bot", own app_id, own botOpenID) and rejects.
	simulateRestart(true)
	setMsg("om_restart_own_app", http.StatusOK, `{"code":0,"data":{"items":[{"message_id":"om_restart_own_app","chat_id":"oc_feedback_01","sender":{"id":"cli_guard_01","id_type":"app_id","sender_type":"app"}}]}}`)
	setMsg("om_restart_other_app", http.StatusOK, `{"code":0,"data":{"items":[{"message_id":"om_restart_other_app","chat_id":"oc_feedback_01","sender":{"id":"cli_other_bot","id_type":"app_id","sender_type":"app"}}]}}`)
	setMsg("om_restart_bot_type", http.StatusOK, `{"code":0,"data":{"items":[{"message_id":"om_restart_bot_type","chat_id":"oc_feedback_01","sender":{"id":"ou_any_bot","id_type":"open_id","sender_type":"bot"}}]}}`)
	setMsg("om_restart_own_open_id", http.StatusOK, `{"code":0,"data":{"items":[{"message_id":"om_restart_own_open_id","chat_id":"oc_feedback_01","sender":{"id":"ou_bot_guard","id_type":"open_id","sender_type":"user"}}]}}`)

	for _, tc := range []struct {
		name      string
		msgID     string
		wantSub   string
		noMention bool
		keepBotID bool
	}{
		{"own_app_sender_type", "om_restart_own_app", "机器人自身", false, false},
		{"other_app_sender_type", "om_restart_other_app", "机器人或应用", false, false},
		{"other_app_even_with_no_mention", "om_restart_other_app", "机器人或应用", true, false},
		{"bot_sender_type", "om_restart_bot_type", "机器人或应用", false, false},
		{"own_bot_open_id", "om_restart_own_open_id", "机器人自身", false, true},
	} {
		simulateRestart(!tc.keepBotID)
		rec, entryID := postWithScopedToken(t, "oc_feedback_01", tc.msgID, "重启后不应回机器人", tc.noMention)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), tc.wantSub) {
			t.Fatalf("%s: expected 400 containing %q, got %d %s", tc.name, tc.wantSub, rec.Code, rec.Body.String())
		}
		if st, _ := sp.approvalStatusForEntry(entryID); st.Status != approvalStatusActive {
			t.Fatalf("%s: rejected reply must not consume approval token, got %+v", tc.name, st)
		}
	}
	if replyHits.Load() != 1 {
		t.Fatalf("post-restart bot/app rejections must not hit Feishu reply API, hits=%d", replyHits.Load())
	}

	// Persisted own bot message in SQLite integration_messages is also rejected locally
	// after restart even when OpenAPI returns 404.
	simulateRestart(true)
	persistedBotEntry := &Entry{
		ID:     "e_persisted_bot_msg",
		Role:   "calico",
		Thread: mainThread,
		Text:   "重启前发出的机器人回复",
		At:     time.Now().Add(-time.Minute),
	}
	sp.mu.Lock()
	sp.st.Entries = append(sp.st.Entries, persistedBotEntry)
	sp.mu.Unlock()
	if err := saveIntegrationMessage(sp.db, IntegrationMessage{
		EntryID:    persistedBotEntry.ID,
		Kind:       feishuKind,
		ChatID:     "oc_feedback_01",
		ExternalID: "om_persisted_bot_404",
		CreatedAt:  time.Now().Add(-time.Minute).Unix(),
	}); err != nil {
		t.Fatalf("saveIntegrationMessage: %v", err)
	}
	recPersisted, entryPersisted := postWithScopedToken(t, "oc_feedback_01", "om_persisted_bot_404", "不应回复历史机器人消息", false)
	if recPersisted.Code != http.StatusBadRequest || !strings.Contains(recPersisted.Body.String(), "机器人自身") {
		t.Fatalf("persisted own message must be rejected: code=%d body=%s", recPersisted.Code, recPersisted.Body.String())
	}
	if getCount("om_persisted_bot_404") != 0 {
		t.Fatalf("persisted own message should be blocked locally without GET, got %d", getCount("om_persisted_bot_404"))
	}
	if st, _ := sp.approvalStatusForEntry(entryPersisted); st.Status != approvalStatusActive {
		t.Fatalf("rejected persisted own message must not consume approval token, got %+v", st)
	}

	// (c) After restart (feedbackMsgChats empty), OpenAPI fallback recovers human sender
	//     metadata, verifies chat_id, restores <at> mention, and backfills cache.
	simulateRestart(true)
	setMsg("om_restart_human_1", http.StatusOK, `{"code":0,"data":{"items":[{"message_id":"om_restart_human_1","chat_id":"oc_feedback_01","sender":{"id":"ou_human_after_restart","id_type":"open_id","sender_type":"user"}}]}}`)
	recHuman1, entryHuman1 := postWithScopedToken(t, "oc_feedback_01", "om_restart_human_1", "重启后已定位并修复。", false)
	if recHuman1.Code != http.StatusOK {
		t.Fatalf("post-restart human reply failed: code=%d body=%s", recHuman1.Code, recHuman1.Body.String())
	}
	if st, _ := sp.approvalStatusForEntry(entryHuman1); st.Status != approvalStatusUsed {
		t.Fatalf("successful post-restart reply must consume token, got %+v", st)
	}
	mockMu.Lock()
	path1, raw1, txt1 := lastReplyPath, lastRawContent, lastReplyText
	mockMu.Unlock()
	wantHuman1 := `<at user_id="ou_human_after_restart">陈同学</at> 重启后已定位并修复。`
	if path1 != "/open-apis/im/v1/messages/om_restart_human_1/reply" || txt1 != wantHuman1 {
		t.Fatalf("post-restart mention recovery mismatch: path=%q text=%q want=%q", path1, txt1, wantHuman1)
	}
	if strings.Contains(raw1, `\u003c`) || strings.Contains(raw1, `\u003e`) {
		t.Fatalf("recovered mention JSON must not escape angle brackets: %s", raw1)
	}
	if getCount("om_restart_human_1") != 1 {
		t.Fatalf("expected 1 OpenAPI GET for om_restart_human_1, got %d", getCount("om_restart_human_1"))
	}

	// Verify feedbackMsgChats was backfilled: second reply uses cache without extra GET.
	recHuman2, _ := postWithScopedToken(t, "oc_feedback_01", "om_restart_human_1", "补充一条回归结论。", false)
	if recHuman2.Code != http.StatusOK {
		t.Fatalf("second reply after cache backfill failed: code=%d body=%s", recHuman2.Code, recHuman2.Body.String())
	}
	if getCount("om_restart_human_1") != 1 {
		t.Fatalf("second reply should hit backfilled feedbackMsgChats cache, got %d GETs", getCount("om_restart_human_1"))
	}
	mockMu.Lock()
	txt2 := lastReplyText
	mockMu.Unlock()
	if txt2 != `<at user_id="ou_human_after_restart">陈同学</at> 补充一条回归结论。` {
		t.Fatalf("cached reply text mismatch: %q", txt2)
	}

	// Inline sender_name in message.get avoids an extra contact API lookup.
	beforeContacts := contactHits.Load()
	setMsg("om_restart_inline_name", http.StatusOK, `{"code":0,"data":{"items":[{"message_id":"om_restart_inline_name","chat_id":"oc_feedback_01","sender":{"id":"ou_inline_user","id_type":"open_id","sender_type":"user","sender_name":"赵同学"}}]}}`)
	recInline, _ := postWithScopedToken(t, "oc_feedback_01", "om_restart_inline_name", "已核对。", false)
	if recInline.Code != http.StatusOK {
		t.Fatalf("inline sender_name reply failed: code=%d body=%s", recInline.Code, recInline.Body.String())
	}
	mockMu.Lock()
	txtInline := lastReplyText
	mockMu.Unlock()
	if txtInline != `<at user_id="ou_inline_user">赵同学</at> 已核对。` {
		t.Fatalf("inline sender_name mismatch: %q", txtInline)
	}
	if contactHits.Load() != beforeContacts {
		t.Fatalf("inline sender_name should not call contact API: before=%d after=%d", beforeContacts, contactHits.Load())
	}

	// no_mention=true on a post-restart human message suppresses <at> while succeeding.
	simulateRestart(true)
	recNoMention, _ := postWithScopedToken(t, "oc_feedback_01", "om_restart_inline_name", "不艾特纯回复。", true)
	if recNoMention.Code != http.StatusOK {
		t.Fatalf("post-restart no_mention reply failed: code=%d body=%s", recNoMention.Code, recNoMention.Body.String())
	}
	mockMu.Lock()
	txtNM := lastReplyText
	mockMu.Unlock()
	if txtNM != "不艾特纯回复。" {
		t.Fatalf("no_mention reply should omit <at>, got %q", txtNM)
	}

	// OpenAPI lookup error (e.g. 500/403) degrades gracefully without blocking reply.
	simulateRestart(true)
	setMsg("om_restart_api_err", http.StatusForbidden, `{"code":99991672,"msg":"no permission"}`)
	recDegrade, _ := postWithScopedToken(t, "oc_feedback_01", "om_restart_api_err", "查单失败降级发送。", false)
	if recDegrade.Code != http.StatusOK {
		t.Fatalf("OpenAPI error should degrade cleanly: code=%d body=%s", recDegrade.Code, recDegrade.Body.String())
	}
	mockMu.Lock()
	txtDegrade := lastReplyText
	mockMu.Unlock()
	if txtDegrade != "查单失败降级发送。" {
		t.Fatalf("degraded reply should omit <at>, got %q", txtDegrade)
	}

	// (d) After restart (feedbackMsgChats empty), OpenAPI fallback detects cross-chat
	//     chat_id mismatch and rejects (both with and without no_mention), without
	//     calling Feishu reply API, consuming approval token, or poisoning cache.
	simulateRestart(true)
	setMsg("om_restart_cross_chat", http.StatusOK, `{"code":0,"data":{"items":[{"message_id":"om_restart_cross_chat","chat_id":"oc_feedback_02","sender":{"id":"ou_other_group_user","id_type":"open_id","sender_type":"user"}}]}}`)
	hitsBeforeCross := replyHits.Load()
	for _, nm := range []bool{false, true} {
		recCross, entryCross := postWithScopedToken(t, "oc_feedback_01", "om_restart_cross_chat", "跨群不应发送", nm)
		if recCross.Code != http.StatusBadRequest || !strings.Contains(recCross.Body.String(), "不匹配") {
			t.Fatalf("cross-chat (no_mention=%v) must fail 400: code=%d body=%s", nm, recCross.Code, recCross.Body.String())
		}
		if st, _ := sp.approvalStatusForEntry(entryCross); st.Status != approvalStatusActive {
			t.Fatalf("rejected cross-chat reply must not consume token, got %+v", st)
		}
	}
	if replyHits.Load() != hitsBeforeCross {
		t.Fatalf("rejected cross-chat replies must not hit Feishu reply API: before=%d after=%d", hitsBeforeCross, replyHits.Load())
	}
	sp.feishu.mu.RLock()
	_, cachedCross := sp.feishu.feedbackMsgChats["om_restart_cross_chat"]
	sp.feishu.mu.RUnlock()
	if cachedCross {
		t.Fatalf("rejected cross-chat message must not be cached in feedbackMsgChats")
	}
}

func TestFeishuFeedbackReplyGuardsConcurrentRace(t *testing.T) {
	t.Parallel()

	var (
		seq      atomic.Int32
		sentMu   sync.Mutex
		sentText = map[string]string{}
	)
	feishuSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"t-race-token","expire":7200}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/open-apis/contact/v3/users/"):
			_, _ = w.Write([]byte(`{"code":0,"data":{"user":{"name":"并发用户"}}}`))
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages/") && strings.HasSuffix(r.URL.Path, "/reply"):
			raw, _ := io.ReadAll(r.Body)
			var reqBody struct {
				Content string `json:"content"`
			}
			_ = json.Unmarshal(raw, &reqBody)
			var inner struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal([]byte(reqBody.Content), &inner)
			id := fmt.Sprintf("om_race_sent_%d", seq.Add(1))
			sentMu.Lock()
			sentText[id] = inner.Text
			sentMu.Unlock()
			_, _ = w.Write([]byte(`{"code":0,"msg":"success","data":{"message_id":"` + id + `","chat_id":"oc_race_fb"}}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages/"):
			mid := strings.TrimPrefix(r.URL.Path, "/open-apis/im/v1/messages/")
			switch {
			case strings.HasPrefix(mid, "om_race_app_"):
				_, _ = w.Write([]byte(`{"code":0,"data":{"items":[{"message_id":"` + mid + `","chat_id":"oc_race_fb","sender":{"id":"cli_race_01","id_type":"app_id","sender_type":"app"}}]}}`))
			case strings.HasPrefix(mid, "om_race_cross_"):
				_, _ = w.Write([]byte(`{"code":0,"data":{"items":[{"message_id":"` + mid + `","chat_id":"oc_other_grp","sender":{"id":"ou_race_other","id_type":"open_id","sender_type":"user"}}]}}`))
			case strings.HasPrefix(mid, "om_race_human_"):
				_, _ = w.Write([]byte(`{"code":0,"data":{"items":[{"message_id":"` + mid + `","chat_id":"oc_race_fb","sender":{"id":"ou_race_human","id_type":"open_id","sender_type":"user"}}]}}`))
			default:
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"code":230011,"msg":"not found"}`))
			}
		default:
			_, _ = w.Write([]byte(`{"code":0,"data":{}}`))
		}
	}))
	defer feishuSrv.Close()

	dir := t.TempDir()
	s := &Server{token: "tok-race", home: dir}
	sp, err := newSuper(s, dir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	defer func() {
		sp.feishuOnboard.Close()
		_ = sp.db.Close()
	}()
	s.sup = sp
	fa := sp.feishu
	fa.baseURLOverride = feishuSrv.URL
	fa.httpClient = feishuSrv.Client()

	cfg := FeishuConfig{
		Region:          "cn",
		AppID:           "cli_race_01",
		AllowOpenIDs:    []string{"ou_owner_race"},
		FeedbackChatIDs: []string{"oc_race_fb"},
	}
	cfgJSON, _ := json.Marshal(cfg)
	en := true
	if _, err := sp.integrations.Save(feishuKind, SaveRequest{
		Enabled: &en,
		Config:  cfgJSON,
		Secrets: map[string]string{"app_id": "cli_race_01", "app_secret": "sec_race_secret"},
	}); err != nil {
		t.Fatalf("save feishu config: %v", err)
	}
	fa.mu.Lock()
	fa.activeCfg = cfg
	fa.activeClient = fa.newSDKClient("cli_race_01", "sec_race_secret", "cn")
	fa.botOpenID = "ou_bot_race"
	fa.mu.Unlock()
	fa.recordSentCard("om_race_mem_own", "已回复")

	ctx := context.Background()
	var wg sync.WaitGroup
	errCh := make(chan error, 128)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 12; i++ {
				switch i % 5 {
				case 0:
					if _, err := fa.ReplyFeedbackGroup(ctx, "oc_race_fb", "om_race_mem_own", "self"); err == nil {
						errCh <- fmt.Errorf("goroutine %d: expected mem self-reply rejection", id)
					}
				case 1:
					if _, err := fa.ReplyFeedbackGroup(ctx, "oc_race_fb", fmt.Sprintf("om_race_app_%d", i%3), "app"); err == nil {
						errCh <- fmt.Errorf("goroutine %d: expected API app rejection", id)
					}
				case 2:
					if _, err := fa.ReplyFeedbackGroup(ctx, "oc_race_fb", fmt.Sprintf("om_race_cross_%d", i%3), "cross"); err == nil {
						errCh <- fmt.Errorf("goroutine %d: expected API cross-chat rejection", id)
					}
				case 3:
					rcpt, err := fa.ReplyFeedbackGroup(ctx, "oc_race_fb", fmt.Sprintf("om_race_human_%d", i%4), "ok")
					if err != nil {
						errCh <- fmt.Errorf("goroutine %d: human reply failed: %w", id, err)
						continue
					}
					sentMu.Lock()
					got := sentText[rcpt.ExternalID]
					sentMu.Unlock()
					if !strings.HasPrefix(got, `<at user_id="ou_race_human">并发用户</at> `) {
						errCh <- fmt.Errorf("goroutine %d: missing recovered mention in %q", id, got)
					}
				case 4:
					fa.recordSentCard(fmt.Sprintf("om_race_extra_%d_%d", id, i), "note")
					fa.recordFeedbackMessage(fmt.Sprintf("om_race_fb_%d_%d", id, i), "oc_race_fb", "ou_race_human", "并发用户")
				}
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}

func TestGitForgeControlledCommentGitHubAndCLIProvider(t *testing.T) {
	t.Parallel()
	// 1. Thread parser checks.
	if p, r, n, ok := gitforge.ParseThread("github:octo/calico#42"); !ok || p != "github" || r != "octo/calico" || n != 42 {
		t.Fatalf("parseForgeThread github failed: %q %q %d %v", p, r, n, ok)
	}
	if p, r, n, ok := gitforge.ParseThread("myforge:team/sub/repo!18"); !ok || p != "myforge" || r != "team/sub/repo" || n != 18 {
		t.Fatalf("parseForgeThread bang failed: %q %q %d %v", p, r, n, ok)
	}
	for _, bad := range []string{"", "github:octo/calico", "github:badrepo#1", "github:octo/calico#0", "no-colon#1"} {
		if _, _, _, ok := gitforge.ParseThread(bad); ok {
			t.Fatalf("parseForgeThread(%q) should fail", bad)
		}
	}

	// 2. GitHubProvider controlled comment via HTTP API.
	const testPAT = "ghp_secret_comment_token_12345"
	var ghHits atomic.Int32
	var gotPath, gotAuth, gotBody string
	var forceForbidden atomic.Bool
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/repos/octo/calico/issues/42/comments" {
			ghHits.Add(1)
			gotPath = r.URL.Path
			gotAuth = r.Header.Get("Authorization")
			if forceForbidden.Load() {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"message":"Resource not accessible by personal access token"}`))
				return
			}
			var payload struct {
				Body string `json:"body"`
			}
			_ = json.NewDecoder(r.Body).Decode(&payload)
			gotBody = payload.Body
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":987654,"html_url":"https://github.com/octo/calico/pull/42#issuecomment-987654"}`))
			return
		}
		_, _ = w.Write([]byte(`{"login":"octo"}`))
	}))
	defer ghSrv.Close()

	dir := t.TempDir()
	// Also place a local CLIProvider manifest with comment_cmd (stdin_body: true).
	provDir := filepath.Join(dir, "providers")
	if err := os.MkdirAll(provDir, 0o700); err != nil {
		t.Fatalf("mkdir providers: %v", err)
	}
	scriptPath := filepath.Join(dir, "mock-forge-cli.sh")
	capturePath := filepath.Join(dir, "captured-comment.txt")
	script := `#!/bin/sh
if [ "$1" = "probe" ]; then
  echo '{"user":"alice","repos":["team/service"]}'
  exit 0
fi
if [ "$1" = "comment" ]; then
  BODY="$(cat)"
  printf '%s|%s|%s|%s\n' "$2" "$3" "$4" "$BODY" > "` + capturePath + `"
  echo '{"id":"cmt-77","url":"https://git.example.com/team/service/merge_requests/19#note_77"}'
  exit 0
fi
echo '[]'
`
	if err := writeExecFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write mock cli: %v", err)
	}
	manifest := map[string]any{
		"kind":     "myforge",
		"name":     "MyForge",
		"term_pr":  "MR",
		"probe":    map[string]any{"cmd": []string{scriptPath, "probe"}, "user_path": "user"},
		"poll_cmd": []string{scriptPath, "poll"},
		"comment_cmd": map[string]any{
			"cmd":        []string{scriptPath, "comment", "{{repo}}", "{{mr}}", "{{kind}}"},
			"stdin_body": true,
			"id_path":    "id",
			"url_path":   "url",
		},
	}
	mBytes, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(provDir, "myforge.json"), mBytes, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}

	s := &Server{token: "tok-forge", home: dir}
	sp, err := newSuper(s, dir)
	if err != nil {
		t.Fatalf("newSuper: %v", err)
	}
	defer func() {
		sp.feishuOnboard.Close()
		sp.db.Close()
	}()
	s.sup = sp

	ghAdapter := sp.integrations.Adapter(gitforge.GitHubKind).(forgeIntegration)
	ghProv := ghAdapter.Provider().(*gitforge.GitHubProvider)
	ghProv.BaseURL = ghSrv.URL
	ghProv.HTTPClient = ghSrv.Client()

	en := true
	if _, err := sp.integrations.Save(gitforge.GitHubKind, SaveRequest{
		Enabled: &en,
		Config:  json.RawMessage(`{"auth_mode":"pat","repos":["octo/calico"],"handle_mode":"advise","configured":true}`),
		Secrets: map[string]string{"pat": testPAT},
	}); err != nil {
		t.Fatalf("save github config: %v", err)
	}
	if _, err := sp.integrations.Save("myforge", SaveRequest{
		Enabled: &en,
		Config:  json.RawMessage(`{"auth_mode":"cli","repos":["team/service"],"handle_mode":"advise","configured":true}`),
	}); err != nil {
		t.Fatalf("save myforge config: %v", err)
	}

	mux := http.NewServeMux()
	s.superRoutes(mux)

	// Guardrails: unauth, missing confirm, provider mismatch.
	recUnauth := httptest.NewRecorder()
	mux.ServeHTTP(recUnauth, authedReq(http.MethodPost, "/api/super/integrations/github/comment", `{"thread":"github:octo/calico#42","body":"LGTM","confirm":true}`, ""))
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth status=%d, want 401", recUnauth.Code)
	}
	recNoConfirm := httptest.NewRecorder()
	mux.ServeHTTP(recNoConfirm, authedReq(http.MethodPost, "/api/super/integrations/github/comment", `{"thread":"github:octo/calico#42","body":"LGTM"}`, s.token))
	if recNoConfirm.Code != http.StatusBadRequest {
		t.Fatalf("no confirm status=%d, want 400", recNoConfirm.Code)
	}
	recMismatch := httptest.NewRecorder()
	mux.ServeHTTP(recMismatch, authedReq(http.MethodPost, "/api/super/integrations/github/comment", `{"thread":"myforge:team/service#19","body":"LGTM","confirm":true,"approval_token":"`+mustActivateTestApprovalFor(t, sp, approvalActionForgeComment, "")+`"}`, s.token))
	if recMismatch.Code != http.StatusBadRequest {
		t.Fatalf("provider mismatch status=%d, want 400", recMismatch.Code)
	}
	if ghHits.Load() != 0 {
		t.Fatalf("rejected comments must not call GitHub, hits=%d", ghHits.Load())
	}

	// Confirmed GitHub comment succeeds.
	recGH := httptest.NewRecorder()
	mux.ServeHTTP(recGH, authedReq(http.MethodPost, "/api/super/integrations/github/comment", `{"thread":"github:octo/calico#42","body":"已核对单测与边界，建议合并。","confirm":true,"approval_token":"`+mustActivateTestApprovalFor(t, sp, approvalActionForgeComment, "")+`"}`, s.token))
	if recGH.Code != http.StatusOK {
		t.Fatalf("github comment status=%d body=%s", recGH.Code, recGH.Body.String())
	}
	if ghHits.Load() != 1 || gotPath != "/repos/octo/calico/issues/42/comments" || gotAuth != "Bearer "+testPAT || gotBody != "已核对单测与边界，建议合并。" {
		t.Fatalf("unexpected github call: hits=%d path=%q body=%q", ghHits.Load(), gotPath, gotBody)
	}
	if strings.Contains(recGH.Body.String(), testPAT) {
		t.Fatalf("response leaked PAT!")
	}
	var ghResp struct {
		OK        bool   `json:"ok"`
		CommentID string `json:"comment_id"`
		URL       string `json:"url"`
	}
	_ = json.Unmarshal(recGH.Body.Bytes(), &ghResp)
	if !ghResp.OK || ghResp.CommentID != "987654" || !strings.Contains(ghResp.URL, "#issuecomment-987654") {
		t.Fatalf("unexpected github response: %s", recGH.Body.String())
	}

	// Read-only PAT 403 yields clear actionable error without leaking secret.
	forceForbidden.Store(true)
	rec403 := httptest.NewRecorder()
	mux.ServeHTTP(rec403, authedReq(http.MethodPost, "/api/super/integrations/github/comment", `{"thread":"github:octo/calico#42","body":"retry","confirm":true,"approval_token":"`+mustActivateTestApprovalFor(t, sp, approvalActionForgeComment, "")+`"}`, s.token))
	if rec403.Code != http.StatusBadRequest || !strings.Contains(rec403.Body.String(), "评论写入权限") || strings.Contains(rec403.Body.String(), testPAT) {
		t.Fatalf("403 error handling unexpected: code=%d body=%s", rec403.Code, rec403.Body.String())
	}

	// Confirmed CLIProvider comment succeeds with multiline stdin_body.
	recCLI := httptest.NewRecorder()
	mux.ServeHTTP(recCLI, authedReq(http.MethodPost, "/api/super/integrations/myforge/comment", `{"thread":"myforge:team/service#19","body":"第一行建议\n第二行确认","confirm":true,"approval_token":"`+mustActivateTestApprovalFor(t, sp, approvalActionForgeComment, "")+`"}`, s.token))
	if recCLI.Code != http.StatusOK {
		t.Fatalf("cli comment status=%d body=%s", recCLI.Code, recCLI.Body.String())
	}
	var cliResp struct {
		OK        bool   `json:"ok"`
		Provider  string `json:"provider"`
		CommentID string `json:"comment_id"`
		URL       string `json:"url"`
	}
	_ = json.Unmarshal(recCLI.Body.Bytes(), &cliResp)
	if !cliResp.OK || cliResp.Provider != "myforge" || cliResp.CommentID != "cmt-77" || !strings.Contains(cliResp.URL, "note_77") {
		t.Fatalf("unexpected cli comment response: %s", recCLI.Body.String())
	}
	captured, err := os.ReadFile(capturePath)
	if err != nil {
		t.Fatalf("read captured cli comment: %v", err)
	}
	if strings.TrimSpace(string(captured)) != "team/service|19|mr|第一行建议\n第二行确认" {
		t.Fatalf("captured cli comment=%q", string(captured))
	}
}

func TestCLIFeishuReplyAndForgeCommentParsers(t *testing.T) {
	t.Parallel()
	// feishu reply refuses without --confirm.
	if _, err := parseFeishuReply([]string{"--chat", "oc_1", "--reply-to", "om_1", "hello"}, nil, true); err == nil {
		t.Fatalf("parseFeishuReply should fail without --confirm")
	}
	// feishu reply succeeds with --confirm and piped stdin.
	body, err := parseFeishuReply([]string{"--chat", "oc_1", "--reply-to", "om_1", "--confirm", "-"}, bytes.NewBufferString("多行\n回群草稿"), false)
	if err != nil {
		t.Fatalf("parseFeishuReply stdin: %v", err)
	}
	if body["chat_id"] != "oc_1" || body["reply_to_message_id"] != "om_1" || body["confirm"] != true || body["text"] != "多行\n回群草稿" {
		t.Fatalf("unexpected parseFeishuReply body: %+v", body)
	}
	if _, hasNoMention := body["no_mention"]; hasNoMention {
		t.Fatalf("no_mention should be omitted by default: %+v", body)
	}
	// feishu reply supports --no-mention before or after positional text.
	bodyNoMention, err := parseFeishuReply([]string{"--chat", "oc_1", "--reply-to", "om_1", "--confirm", "收到", "--no-mention"}, nil, true)
	if err != nil {
		t.Fatalf("parseFeishuReply --no-mention: %v", err)
	}
	if bodyNoMention["no_mention"] != true || bodyNoMention["text"] != "收到" {
		t.Fatalf("unexpected parseFeishuReply --no-mention body: %+v", bodyNoMention)
	}

	// forge comment refuses without --confirm.
	if _, _, err := parseForgeComment([]string{"--thread", "github:octo/calico#7", "LGTM"}, nil, true); err == nil {
		t.Fatalf("parseForgeComment should fail without --confirm")
	}
	// forge comment parses --thread and piped stdin.
	prov, fbody, err := parseForgeComment([]string{"--thread", "github:octo/calico#7", "--confirm", "-"}, bytes.NewBufferString("确认后发表的评论"), false)
	if err != nil {
		t.Fatalf("parseForgeComment thread: %v", err)
	}
	if prov != "github" || fbody["repo"] != "octo/calico" || fbody["number"] != 7 || fbody["confirm"] != true || fbody["body"] != "确认后发表的评论" {
		t.Fatalf("unexpected parseForgeComment result: prov=%q body=%+v", prov, fbody)
	}
	// forge comment parses explicit --provider/--repo/--number.
	prov2, fbody2, err := parseForgeComment([]string{"--provider", "myforge", "--repo", "org/app", "--number", "15", "--kind", "mr", "--confirm", "looks good"}, nil, true)
	if err != nil {
		t.Fatalf("parseForgeComment explicit flags: %v", err)
	}
	if prov2 != "myforge" || fbody2["repo"] != "org/app" || fbody2["number"] != 15 || fbody2["kind"] != "mr" || fbody2["body"] != "looks good" {
		t.Fatalf("unexpected explicit parseForgeComment: prov=%q body=%+v", prov2, fbody2)
	}
	// Conflicting --provider and --thread fails.
	if _, _, err := parseForgeComment([]string{"--provider", "github", "--thread", "myforge:org/app#15", "--confirm", "hi"}, nil, true); err == nil {
		t.Fatalf("conflicting provider and thread should fail")
	}
}
