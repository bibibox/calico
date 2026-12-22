package calico

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	larksdk "github.com/larksuite/oapi-sdk-go/v3"
	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

func TestFeishuGroupQuotedParentPermErrNotDropped(t *testing.T) {
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	sp.integrations.humanBurst = 20
	ctx := context.Background()

	fa.mu.Lock()
	fa.activeCfg.GroupMentionOnly = true
	fa.activeCfg.FeedbackChatIDs = []string{"oc_fb_quote"}
	fa.mu.Unlock()

	ff.mu.Lock()
	ff.messages["om_parent_noperm"] = fakeFeishuMessage{
		MessageID: "om_parent_noperm",
		Status:    http.StatusForbidden,
		Code:      99991672,
		Msg:       "no permission im:message.group_msg",
	}
	ff.mu.Unlock()

	// 1) Normal group: pure quote + @Calico with parent fetch permission error must NOT be dropped.
	evGroup := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_grp_quote_noperm"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_grp_quote_1"),
				ParentId:    strPtr("om_parent_noperm"),
				ChatId:      strPtr("oc_grp_normal"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"@_user_1"}`),
				Mentions: []*larkim.MentionEvent{
					{Key: strPtr("@_user_1"), Id: &larkim.UserId{OpenId: strPtr("ou_bot_calico")}, Name: strPtr("Calico")},
				},
			},
		},
	}
	before := len(sp.st.Entries)
	if err := fa.handleMessageReceive(ctx, evGroup, sink); err != nil {
		t.Fatalf("handleMessageReceive group quote perm err: %v", err)
	}
	if len(sp.st.Entries) <= before {
		t.Fatal("expected pure quote + @Calico message to be preserved instead of silently dropped")
	}
	got := sp.st.Entries[len(sp.st.Entries)-1].Text
	if !strings.Contains(got, "拉取引用消息/附件失败") || !strings.Contains(got, "im:message.group_msg") {
		t.Fatalf("expected explicit permission hint in group quote error, got:\n%s", got)
	}

	// 2) Feedback group: pure quote + @Calico with parent fetch permission error must NOT be dropped.
	evFB := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_fb_quote_noperm"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_member_external")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_fb_quote_1"),
				ParentId:    strPtr("om_parent_noperm"),
				ChatId:      strPtr("oc_fb_quote"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				Content:     strPtr(`{"text":"@_user_1"}`),
				Mentions: []*larkim.MentionEvent{
					{Key: strPtr("@_user_1"), Id: &larkim.UserId{OpenId: strPtr("ou_bot_calico")}, Name: strPtr("Calico")},
				},
			},
		},
	}
	beforeFB := len(sp.st.Entries)
	if err := fa.handleMessageReceive(ctx, evFB, sink); err != nil {
		t.Fatalf("handleMessageReceive feedback quote perm err: %v", err)
	}
	if len(sp.st.Triggers) == 0 {
		t.Fatal("expected feedback group pure quote + @Calico trigger to be emitted")
	}
	_ = beforeFB
	lastTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
	if !strings.Contains(lastTrig.Text, "拉取引用消息/附件失败") || !strings.Contains(lastTrig.Text, "im:message.group_msg") {
		t.Fatalf("expected explicit permission hint in feedback trigger, got:\n%s", lastTrig.Text)
	}
}

func TestFeishuFileDownloadPermissionHint(t *testing.T) {
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	ctx := context.Background()

	ff.mu.Lock()
	ff.resources["fk_noperm"] = fakeFeishuResource{
		Status: http.StatusForbidden,
		Code:   234008,
		Msg:    "missing scope im:resource",
	}
	ff.mu.Unlock()

	ev := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_file_noperm"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_file_noperm"),
				ChatId:      strPtr("oc_p2p_owner"),
				ChatType:    strPtr("p2p"),
				MessageType: strPtr("file"),
				Content:     strPtr(`{"file_key":"fk_noperm","file_name":"notes.md"}`),
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, ev, sink); err != nil {
		t.Fatalf("handleMessageReceive file perm err: %v", err)
	}
	got := sp.st.Entries[len(sp.st.Entries)-1].Text
	if !strings.Contains(got, "notes.md") || !strings.Contains(got, "im:resource") {
		t.Fatalf("expected explicit im:resource hint for failed file download, got:\n%s", got)
	}
}

func TestFeishuGroupAdjacentSameSenderFiles(t *testing.T) {
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	sp.integrations.humanBurst = 20
	ctx := context.Background()

	fa.mu.Lock()
	fa.activeCfg.GroupMentionOnly = true
	fa.mu.Unlock()

	baseTS := time.Date(2026, 12, 20, 10, 10, 0, 0, time.UTC).UnixMilli()
	mkFileItem := func(id, senderID, fileKey, fileName string, offsetSec int64) map[string]any {
		return map[string]any{
			"message_id":  id,
			"msg_type":    "file",
			"create_time": strconv.FormatInt(baseTS+offsetSec*1000, 10),
			"sender": map[string]any{
				"id":          senderID,
				"id_type":     "open_id",
				"sender_type": "user",
			},
			"body": map[string]any{
				"content": fmt.Sprintf(`{"file_key":%q,"file_name":%q}`, fileKey, fileName),
			},
		}
	}

	ff.mu.Lock()
	ff.resources["fk_old"] = fakeFeishuResource{Data: []byte("old"), FileName: "old.md"}
	ff.resources["fk_other"] = fakeFeishuResource{Data: []byte("other"), FileName: "other.md"}
	ff.resources["fk_a1"] = fakeFeishuResource{Data: []byte("alpha"), FileName: "a1.md"}
	ff.resources["fk_a2"] = fakeFeishuResource{Data: []byte("beta"), FileName: "a2.md"}
	ff.resources["fk_a3"] = fakeFeishuResource{Data: []byte("gamma"), FileName: "a3.md"}
	ff.resources["fk_a4"] = fakeFeishuResource{Data: []byte("delta"), FileName: "a4.md"}
	ff.resources["fk_quoted"] = fakeFeishuResource{Data: []byte("quoted"), FileName: "quoted.md"}

	// Oldest -> newest:
	// - old.md (same sender, -180s -> outside 2m window, MUST NOT download)
	// - other.md (other sender, -30s -> cross-sender, MUST NOT download)
	// - a1.md, a2.md, a3.md, a4.md (same sender, within 2m -> capped to newest 3: a2, a3, a4)
	// - quoted.md (explicitly quoted parent, MUST NOT be downloaded twice)
	ff.messages["om_quoted_file"] = fakeFeishuMessage{
		MessageID: "om_quoted_file",
		MsgType:   "file",
		Content:   `{"file_key":"fk_quoted","file_name":"quoted.md"}`,
	}
	ff.chatHistory["oc_grp_adj"] = fakeFeishuChatHistory{
		Items: []map[string]any{
			mkFileItem("om_a4", "ou_allowed_owner", "fk_a4", "a4.md", -5),
			mkFileItem("om_quoted_file", "ou_allowed_owner", "fk_quoted", "quoted.md", -10),
			mkFileItem("om_a3", "ou_allowed_owner", "fk_a3", "a3.md", -20),
			mkFileItem("om_other", "ou_someone_else", "fk_other", "other.md", -30),
			mkFileItem("om_a2", "ou_allowed_owner", "fk_a2", "a2.md", -40),
			mkFileItem("om_a1", "ou_allowed_owner", "fk_a1", "a1.md", -60),
			mkFileItem("om_old", "ou_allowed_owner", "fk_old", "old.md", -180),
		},
	}
	ff.chatHistory["oc_grp_noperm"] = fakeFeishuChatHistory{
		Status: http.StatusForbidden,
		Code:   99991672,
		Msg:    "missing scope im:message.group_msg",
	}
	ff.mu.Unlock()

	ev := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_grp_adj_1"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_adj_trigger"),
				ChatId:      strPtr("oc_grp_adj"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				CreateTime:  strPtr(strconv.FormatInt(baseTS, 10)),
				Content:     strPtr(`{"text":"@_user_1 请一起看"}`),
				Mentions: []*larkim.MentionEvent{
					{Key: strPtr("@_user_1"), Id: &larkim.UserId{OpenId: strPtr("ou_bot_calico")}, Name: strPtr("Calico")},
				},
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, ev, sink); err != nil {
		t.Fatalf("handleMessageReceive adj files: %v", err)
	}
	got := sp.st.Entries[len(sp.st.Entries)-1].Text
	paths := extractAttachmentPaths(got)
	joined := strings.Join(paths, "\n")

	for _, want := range []string{"quoted.md", "a3.md", "a4.md"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected attachment %s in %v\nfull text:\n%s", want, paths, got)
		}
	}
	for _, forbid := range []string{"old.md", "other.md", "a1.md", "a2.md"} {
		if strings.Contains(joined, forbid) {
			t.Fatalf("forbidden attachment %s must NOT be downloaded, got %v", forbid, paths)
		}
	}
	if len(paths) != 3 {
		t.Fatalf("expected 3 unique adjacent attachments (capped), got %d: %v", len(paths), paths)
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected downloaded file to exist at %s: %v", p, err)
		}
	}

	// Missing im:message.group_msg on group list should silently skip adjacent auto-fetch.
	evNoPerm := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_grp_adj_noperm"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_adj_noperm"),
				ChatId:      strPtr("oc_grp_noperm"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				CreateTime:  strPtr(strconv.FormatInt(baseTS, 10)),
				Content:     strPtr(`{"text":"@_user_1 你好"}`),
				Mentions: []*larkim.MentionEvent{
					{Key: strPtr("@_user_1"), Id: &larkim.UserId{OpenId: strPtr("ou_bot_calico")}, Name: strPtr("Calico")},
				},
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, evNoPerm, sink); err != nil {
		t.Fatalf("handleMessageReceive noperm group: %v", err)
	}
	if gotNP := sp.st.Entries[len(sp.st.Entries)-1].Text; gotNP != "你好" {
		t.Fatalf("expected clean main text when group history lacks permission, got %q", gotNP)
	}
}

func TestFeishuPostEmbeddedMediaAndFile(t *testing.T) {
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	ctx := context.Background()

	ff.mu.Lock()
	ff.resources["fk_post_doc"] = fakeFeishuResource{Data: []byte("# spec\n"), FileName: "spec.md"}
	ff.resources["fk_post_vid"] = fakeFeishuResource{Data: []byte("mp4-bytes"), FileName: "demo.mp4"}
	ff.mu.Unlock()

	rawPost := `{"title":"需求附件","content":[[{"tag":"text","text":"请查看"}],[{"tag":"file","file_key":"fk_post_doc","file_name":"spec.md"}],[{"tag":"media","file_key":"fk_post_vid","file_name":"demo.mp4"}]]}`
	txt, imgs, files := parseFeishuPostContentMedia(rawPost)
	if len(imgs) != 0 {
		t.Fatalf("expected 0 images, got %v", imgs)
	}
	if len(files) != 2 || files[0].FileKey != "fk_post_doc" || files[1].FileKey != "fk_post_vid" {
		t.Fatalf("unexpected extracted post files: %+v", files)
	}
	if !strings.Contains(txt, "spec.md") || !strings.Contains(txt, "demo.mp4") {
		t.Fatalf("expected filenames in parsed post text, got %q", txt)
	}

	ev := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_post_files"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_post_files"),
				ChatId:      strPtr("oc_p2p_owner"),
				ChatType:    strPtr("p2p"),
				MessageType: strPtr("post"),
				Content:     strPtr(rawPost),
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, ev, sink); err != nil {
		t.Fatalf("handleMessageReceive post files: %v", err)
	}
	got := sp.st.Entries[len(sp.st.Entries)-1].Text
	paths := extractAttachmentPaths(got)
	if len(paths) != 2 {
		t.Fatalf("expected 2 downloaded attachments from post, got %v\ntext:\n%s", paths, got)
	}
	joined := strings.Join(paths, "\n")
	if !strings.Contains(joined, "spec.md") || !strings.Contains(joined, "demo.mp4") {
		t.Fatalf("expected spec.md and demo.mp4 in attachments, got %v", paths)
	}
}

func TestFeishuSDKBaseHTTPTimeoutCoversFileTimeout(t *testing.T) {
	if got := feishuSDKBaseHTTPTimeout(); got < feishuFileTimeout {
		t.Fatalf("feishuSDKBaseHTTPTimeout() = %v, want >= feishuFileTimeout (%v)", got, feishuFileTimeout)
	}
	if feishuSDKBaseHTTPTimeout() < 25*time.Second {
		t.Fatalf("expected base HTTP timeout >= 25s, got %v", feishuSDKBaseHTTPTimeout())
	}
}

func TestFeishuDownloadResourceRealJSONNotMisclassified(t *testing.T) {
	_, _, fa, _, _ := setupFeishuTestHarness(t)
	ctx := context.Background()

	var respBody atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","tenant_access_token":"t-json-test","expire":7200}`))
			return
		}
		_, _ = w.Write([]byte(respBody.Load().(string)))
	}))
	defer srv.Close()

	client := larksdk.NewClient("cli_test", "sec_test", larksdk.WithOpenBaseUrl(srv.URL))

	// 1) Real user .json with "code" field (no "msg") must be saved.
	respBody.Store(`{"code":200,"data":{"ok":true}}`)
	p1, err := fa.downloadResourceWithLimit(ctx, client, "om_j1", "fk_j1", "file", "config.json", 1<<20, 5*time.Second)
	if err != nil {
		t.Fatalf("expected real .json (no msg) to succeed, got error: %v", err)
	}
	data1, _ := os.ReadFile(p1)
	if string(data1) != `{"code":200,"data":{"ok":true}}` {
		t.Fatalf("unexpected saved json content: %q", string(data1))
	}

	// 2) Real user .json with "code", "msg", AND domain field "retries" must be saved.
	respBody.Store(`{"code":404,"msg":"fallback","retries":3}`)
	p2, err := fa.downloadResourceWithLimit(ctx, client, "om_j2", "fk_j2", "file", "retry.json", 1<<20, 5*time.Second)
	if err != nil {
		t.Fatalf("expected real .json (extra domain field) to succeed, got error: %v", err)
	}
	data2, _ := os.ReadFile(p2)
	if string(data2) != `{"code":404,"msg":"fallback","retries":3}` {
		t.Fatalf("unexpected saved json content: %q", string(data2))
	}

	// 3) Actual Feishu API error JSON envelope must still fail with code/msg.
	respBody.Store(`{"code":234001,"msg":"file not found"}`)
	if _, err := fa.downloadResourceWithLimit(ctx, client, "om_j3", "fk_j3", "file", "missing.json", 1<<20, 5*time.Second); err == nil {
		t.Fatal("expected real Feishu API error JSON to fail")
	} else if !strings.Contains(err.Error(), "234001") {
		t.Fatalf("expected error code 234001, got: %v", err)
	}
}

func TestFeishuGroupBareMentionAfterFileAndQuoteNoAutoFetch(t *testing.T) {
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	sp.integrations.humanBurst = 20
	ctx := context.Background()

	fa.mu.Lock()
	fa.activeCfg.GroupMentionOnly = true
	fa.activeCfg.FeedbackChatIDs = []string{"oc_fb_bare"}
	fa.mu.Unlock()

	baseTS := time.Date(2026, 12, 20, 10, 30, 0, 0, time.UTC).UnixMilli()
	mkFileItem := func(id, senderID, fileKey, fileName string, offsetSec int64) map[string]any {
		return map[string]any{
			"message_id":  id,
			"msg_type":    "file",
			"create_time": strconv.FormatInt(baseTS+offsetSec*1000, 10),
			"sender": map[string]any{
				"id":          senderID,
				"id_type":     "open_id",
				"sender_type": "user",
			},
			"body": map[string]any{
				"content": fmt.Sprintf(`{"file_key":%q,"file_name":%q}`, fileKey, fileName),
			},
		}
	}

	ff.mu.Lock()
	ff.resources["fk_bare_doc"] = fakeFeishuResource{Data: []byte("# bare md\n"), FileName: "notes.md"}
	ff.resources["fk_bare_fb"] = fakeFeishuResource{Data: []byte("# fb bare md\n"), FileName: "fb.md"}
	ff.messages["om_plain_parent"] = fakeFeishuMessage{
		MessageID: "om_plain_parent",
		MsgType:   "text",
		Content:   `{"text":"只是普通文本引用"}`,
	}
	ff.chatHistory["oc_grp_bare"] = fakeFeishuChatHistory{
		Items: []map[string]any{
			mkFileItem("om_bare_md", "ou_allowed_owner", "fk_bare_doc", "notes.md", -10),
		},
	}
	ff.chatHistory["oc_grp_empty"] = fakeFeishuChatHistory{
		Items: []map[string]any{},
	}
	ff.chatHistory["oc_fb_bare"] = fakeFeishuChatHistory{
		Items: []map[string]any{
			mkFileItem("om_fb_md", "ou_member_external", "fk_bare_fb", "fb.md", -10),
		},
	}
	ff.mu.Unlock()

	// 1) Normal group: bare @Calico (empty text after stripping mention) right after notes.md
	// must auto-download notes.md and deliver it instead of dropping.
	before := len(sp.st.Entries)
	evBare := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_bare_md"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_bare_at"),
				ChatId:      strPtr("oc_grp_bare"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				CreateTime:  strPtr(strconv.FormatInt(baseTS, 10)),
				Content:     strPtr(`{"text":"@_user_1"}`),
				Mentions: []*larkim.MentionEvent{
					{Key: strPtr("@_user_1"), Id: &larkim.UserId{OpenId: strPtr("ou_bot_calico")}, Name: strPtr("Calico")},
				},
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, evBare, sink); err != nil {
		t.Fatalf("handleMessageReceive bare @ after md: %v", err)
	}
	if len(sp.st.Entries) != before+1 {
		t.Fatalf("expected bare @Calico after notes.md to be delivered, entries %d -> %d", before, len(sp.st.Entries))
	}
	gotBare := sp.st.Entries[len(sp.st.Entries)-1].Text
	barePaths := extractAttachmentPaths(gotBare)
	if len(barePaths) != 1 || !strings.Contains(barePaths[0], "notes.md") {
		t.Fatalf("expected notes.md attachment on bare @Calico, got:\n%s", gotBare)
	}
	if _, err := os.Stat(barePaths[0]); err != nil {
		t.Fatalf("expected downloaded notes.md at %s: %v", barePaths[0], err)
	}

	// 2) Normal group: bare @Calico with NO adjacent file must still be dropped silently.
	beforeEmpty := len(sp.st.Entries)
	evEmpty := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_bare_empty"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_bare_empty"),
				ChatId:      strPtr("oc_grp_empty"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				CreateTime:  strPtr(strconv.FormatInt(baseTS, 10)),
				Content:     strPtr(`{"text":"@_user_1"}`),
				Mentions: []*larkim.MentionEvent{
					{Key: strPtr("@_user_1"), Id: &larkim.UserId{OpenId: strPtr("ou_bot_calico")}, Name: strPtr("Calico")},
				},
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, evEmpty, sink); err != nil {
		t.Fatalf("handleMessageReceive bare empty: %v", err)
	}
	if len(sp.st.Entries) != beforeEmpty {
		t.Fatalf("expected bare @Calico with no adjacent file to be dropped, entries %d -> %d", beforeEmpty, len(sp.st.Entries))
	}

	// 3) Normal group: explicit parentID quoting plain text must NOT auto-fetch adjacent notes.md.
	evQuoteText := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_quote_text_no_adj"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_quote_text_1"),
				ParentId:    strPtr("om_plain_parent"),
				ChatId:      strPtr("oc_grp_bare"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				CreateTime:  strPtr(strconv.FormatInt(baseTS, 10)),
				Content:     strPtr(`{"text":"@_user_1 回复这条文字"}`),
				Mentions: []*larkim.MentionEvent{
					{Key: strPtr("@_user_1"), Id: &larkim.UserId{OpenId: strPtr("ou_bot_calico")}, Name: strPtr("Calico")},
				},
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, evQuoteText, sink); err != nil {
		t.Fatalf("handleMessageReceive quote plain text: %v", err)
	}
	gotQT := sp.st.Entries[len(sp.st.Entries)-1].Text
	if paths := extractAttachmentPaths(gotQT); len(paths) != 0 {
		t.Fatalf("expected NO auto-fetched attachment when parentID is set, got %v\ntext:\n%s", paths, gotQT)
	}

	// 4) Feedback group: bare @Calico after fb.md must also auto-download fb.md and emit trigger.
	beforeTrig := len(sp.st.Triggers)
	evFBBare := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_fb_bare_md"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_member_external")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_fb_bare_at"),
				ChatId:      strPtr("oc_fb_bare"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				CreateTime:  strPtr(strconv.FormatInt(baseTS, 10)),
				Content:     strPtr(`{"text":"@_user_1"}`),
				Mentions: []*larkim.MentionEvent{
					{Key: strPtr("@_user_1"), Id: &larkim.UserId{OpenId: strPtr("ou_bot_calico")}, Name: strPtr("Calico")},
				},
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, evFBBare, sink); err != nil {
		t.Fatalf("handleMessageReceive feedback bare @: %v", err)
	}
	if len(sp.st.Triggers) != beforeTrig+1 {
		t.Fatalf("expected feedback bare @Calico after fb.md to emit trigger, count %d -> %d", beforeTrig, len(sp.st.Triggers))
	}
	lastTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
	if !strings.Contains(lastTrig.Text, "fb.md") {
		t.Fatalf("expected fb.md attachment in feedback trigger, got:\n%s", lastTrig.Text)
	}
}
