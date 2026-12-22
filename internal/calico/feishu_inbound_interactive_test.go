package calico

import (
	"context"
	"os"
	"strings"
	"testing"

	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
)

func TestParseFeishuInteractiveContentEdgeCases(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		raw            string
		wantText       string
		wantImgs       []string
		wantDowngraded bool
	}{
		{
			name: "card_1_0_flattened_links_and_at",
			raw: `{
				"title": "告警摘要",
				"elements": [
					[
						{"tag": "text", "text": "任务失败："},
						{"tag": "a", "text": "查看日志", "href": "https://example.com/logs/1"},
						{"tag": "text", "text": "，联系 "},
						{"tag": "at", "user_name": "Alice"}
					],
					[
						{"tag": "a", "href": "https://example.com/only-href"},
						{"tag": "text", "text": " / "},
						{"tag": "a", "text": "纯文案链接"}
					],
					[
						{"tag": "img", "image_key": "img_flat_1"}
					]
				]
			}`,
			wantText: "告警摘要\n任务失败：[查看日志](https://example.com/logs/1)，联系 @Alice\nhttps://example.com/only-href / 纯文案链接",
			wantImgs: []string{"img_flat_1"},
		},
		{
			name: "card_1_0_raw_header_fields_note_standalone_a",
			raw: `{
				"header": {
					"title": {"tag": "plain_text", "content": "构建提醒"},
					"subtitle": {"tag": "plain_text", "content": "CI 流水线"}
				},
				"elements": [
					{"tag": "div", "text": {"tag": "lark_md", "content": "请查看 [构建报告](https://example.com/ci/42)"}},
					{"tag": "div", "fields": [
						{"is_short": true, "text": {"tag": "plain_text", "content": "分支：main"}},
						{"is_short": true, "text": {"tag": "lark_md", "content": "**结果**：通过"}}
					]},
					{"tag": "a", "text": "独立链接", "href": "https://example.com/standalone"},
					{"tag": "note", "elements": [{"tag": "plain_text", "content": "自动通知"}]},
					{"tag": "action", "actions": [{"tag": "button", "text": {"tag": "plain_text", "content": "忽略按钮"}}]},
					{"tag": "hr"},
					{"tag": "img", "img_key": "img_card1_1"}
				]
			}`,
			wantText: "构建提醒\nCI 流水线\n请查看 [构建报告](https://example.com/ci/42)\n分支：main\n**结果**：通过\n[独立链接](https://example.com/standalone)\n自动通知",
			wantImgs: []string{"img_card1_1"},
		},
		{
			name: "card_2_0_markdown_columns_and_footer_strip",
			raw: `{
				"schema": "2.0",
				"header": {
					"title": {"tag": "plain_text", "content": "发布审批"},
					"subtitle": {"tag": "plain_text", "content": "v0.4.12"}
				},
				"body": {
					"elements": [
						{"tag": "markdown", "content": "变更已就绪，见 [发布单](https://example.com/releases/12)。"},
						{"tag": "column_set", "columns": [
							{"tag": "column", "elements": [{"tag": "plain_text", "content": "环境：staging"}]},
							{"tag": "column", "elements": [{"tag": "markdown", "content": "校验：100%"}]}
						]},
						{"tag": "img", "img_key": "img_card2_1"},
						{"tag": "button", "text": {"tag": "plain_text", "content": "确认发布"}},
						{"tag": "markdown", "content": "` + legacyLarkFooterMarkdown + `"}
					]
				}
			}`,
			wantText: "发布审批\nv0.4.12\n变更已就绪，见 [发布单](https://example.com/releases/12)。\n环境：staging\n校验：100%",
			wantImgs: []string{"img_card2_1"},
		},
		{
			name: "i18n_elements_prefers_zh_cn_and_i18n_header",
			raw: `{
				"header": {
					"title": {"tag": "plain_text", "i18n": {"zh_cn": "中文标题", "en_us": "English Title"}}
				},
				"i18n_elements": {
					"en_us": [
						{"tag": "div", "text": {"tag": "plain_text", "content": "English body"}}
					],
					"zh_cn": [
						{"tag": "div", "text": {"tag": "lark_md", "content": "中文正文 [详情](https://example.com/zh)"}},
						{"tag": "img", "img_key": "img_zh_1"}
					]
				}
			}`,
			wantText: "中文标题\n中文正文 [详情](https://example.com/zh)",
			wantImgs: []string{"img_zh_1"},
		},
		{
			name: "i18n_elements_falls_back_to_en_us",
			raw: `{
				"header": {
					"title": {"tag": "plain_text", "i18n": {"en_us": "Weekly Digest"}}
				},
				"i18n_elements": {
					"en_us": [
						{"tag": "markdown", "content": "See [summary](https://example.com/en)"}
					]
				}
			}`,
			wantText: "Weekly Digest\nSee [summary](https://example.com/en)",
		},
		{
			name:           "downgrade_placeholder_with_title_drops_icon",
			raw:            `{"title":"状态同步","elements":[[{"tag":"img","image_key":"img_v3_placeholder"},{"tag":"text","text":"请升级至最新版本客户端，以查看内容"}]]}`,
			wantText:       "[飞书卡片：状态同步]",
			wantDowngraded: true,
		},
		{
			name:           "downgrade_placeholder_english_no_title",
			raw:            `{"elements":[[{"tag":"text","text":"Please upgrade to the latest version of Lark to view the content."}]]}`,
			wantText:       "",
			wantDowngraded: true,
		},
		{
			name:           "downgrade_placeholder_in_title_drops_icon",
			raw:            `{"title":"请升级至最新版本客户端","elements":[[{"tag":"img","image_key":"img_v3_title_icon"}]]}`,
			wantText:       "",
			wantDowngraded: true,
		},
		{
			name:     "empty_object",
			raw:      `{}`,
			wantText: "",
		},
		{
			name:     "malformed_json",
			raw:      `{not-valid-json`,
			wantText: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotText, gotImgs, gotDowngraded := parseFeishuInteractiveContentMeta(tc.raw)
			if gotText != tc.wantText {
				t.Errorf("text = %q, want %q", gotText, tc.wantText)
			}
			if gotDowngraded != tc.wantDowngraded {
				t.Errorf("downgraded = %v, want %v", gotDowngraded, tc.wantDowngraded)
			}
			if len(gotImgs) != len(tc.wantImgs) {
				t.Fatalf("imgs = %v, want %v", gotImgs, tc.wantImgs)
			}
			for i := range tc.wantImgs {
				if gotImgs[i] != tc.wantImgs[i] {
					t.Errorf("imgs[%d] = %q, want %q", i, gotImgs[i], tc.wantImgs[i])
				}
			}
		})
	}
}

func TestFeishuInboundInteractiveCardsEndToEnd(t *testing.T) {
	t.Parallel()
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	sp.integrations.humanBurst = 30
	ctx := context.Background()

	pngOK := []byte("\x89PNG\r\n\x1a\ninbound-card-image")
	ff.mu.Lock()
	ff.resources["img_inbound_ok"] = fakeFeishuResource{Data: pngOK, FileName: "chart.png"}
	ff.resources["img_inbound_only"] = fakeFeishuResource{Data: pngOK, FileName: "only.png"}
	ff.resources["img_inbound_recovered"] = fakeFeishuResource{Data: pngOK, FileName: "recovered.png"}
	ff.resources["img_v3_card_icon_fail"] = fakeFeishuResource{Code: 14005, Msg: "Resource Has Been Deleted"}
	ff.resources["img_v3_downgrade_icon"] = fakeFeishuResource{Code: 14005, Msg: "Resource Has Been Deleted"}
	ff.mu.Unlock()

	sendP2PCard := func(evID, msgID, content string, mentions []*larkim.MentionEvent) string {
		t.Helper()
		ev := &larkim.P2MessageReceiveV1{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: evID}},
			Event: &larkim.P2MessageReceiveV1Data{
				Sender: &larkim.EventSender{
					SenderType: strPtr("user"),
					SenderId:   &larkim.UserId{OpenId: strPtr("ou_allowed_owner")},
				},
				Message: &larkim.EventMessage{
					MessageId:   strPtr(msgID),
					ChatId:      strPtr("oc_p2p_owner"),
					ChatType:    strPtr("p2p"),
					MessageType: strPtr("interactive"),
					Content:     strPtr(content),
					Mentions:    mentions,
				},
			},
		}
		sp.mu.Lock()
		before := len(sp.st.Entries)
		sp.mu.Unlock()
		if err := fa.handleMessageReceive(ctx, ev, sink); err != nil {
			t.Fatalf("handleMessageReceive(%s): %v", evID, err)
		}
		sp.mu.Lock()
		defer sp.mu.Unlock()
		if len(sp.st.Entries) != before+1 {
			t.Fatalf("%s: expected 1 new entry (before=%d, after=%d)", evID, before, len(sp.st.Entries))
		}
		return sp.st.Entries[len(sp.st.Entries)-1].Text
	}

	assertNoMessageGetCall := func(msgID string) {
		t.Helper()
		ff.mu.Lock()
		defer ff.mu.Unlock()
		target := "/open-apis/im/v1/messages/" + msgID
		for _, c := range ff.calls {
			if c.Method == "GET" && c.Path == target {
				t.Fatalf("unexpected GET %s for non-downgraded interactive card", target)
			}
		}
	}

	// 1) Card 1.0 flattened payload with text, a-link, HTML <p> wrapper, @mention stripping, and deduped image key.
	mentions := []*larkim.MentionEvent{{
		Key:           strPtr("@_user_1"),
		Id:            &larkim.UserId{OpenId: strPtr("ou_bot_calico")},
		MentionedType: strPtr("bot"),
		Name:          strPtr("Calico Test Bot"),
	}}
	card10Flat := `{
		"title": "线上巡检卡片",
		"elements": [
			[
				{"tag": "text", "text": "@_user_1 详见 "},
				{"tag": "a", "text": "排障手册", "href": "https://example.com/runbook"}
			],
			[
				{"tag": "img", "image_key": "img_inbound_ok"},
				{"tag": "img", "image_key": "img_inbound_ok"}
			]
		]
	}`
	got10 := sendP2PCard("evt_in_card_10", "om_in_card_10", card10Flat, mentions)
	assertNoMessageGetCall("om_in_card_10")
	for _, want := range []string{"线上巡检卡片", "详见 [排障手册](https://example.com/runbook)", "附件：\n"} {
		if !strings.Contains(got10, want) {
			t.Fatalf("Card 1.0 inbound missing %q:\n%s", want, got10)
		}
	}
	for _, bad := range []string{"@_user_1", "[飞书 interactive 消息]"} {
		if strings.Contains(got10, bad) {
			t.Fatalf("Card 1.0 inbound should not contain %q:\n%s", bad, got10)
		}
	}
	paths10 := extractAttachmentPaths(got10)
	if len(paths10) != 1 {
		t.Fatalf("Card 1.0 duplicate image key should produce 1 attachment, got %v", paths10)
	}
	if _, err := os.Stat(paths10[0]); err != nil {
		t.Fatalf("saved card image %q missing on disk: %v", paths10[0], err)
	}

	// 2) Card 2.0 payload with markdown, plain_text, columns, downloadable image, non-downloadable icon, button, legacy footer.
	card20JSON, err := marshalCardJSON(map[string]any{
		"schema": "2.0",
		"header": map[string]any{
			"title":    map[string]string{"tag": "plain_text", "content": "发布完成"},
			"subtitle": map[string]string{"tag": "plain_text", "content": "服务 A"},
		},
		"body": map[string]any{
			"elements": []any{
				map[string]any{"tag": "markdown", "content": "请查看 [变更清单](https://example.com/diff/99)"},
				map[string]any{
					"tag": "column_set",
					"columns": []any{
						map[string]any{
							"tag": "column",
							"elements": []any{
								map[string]any{"tag": "plain_text", "content": "耗时：18s"},
							},
						},
					},
				},
				map[string]any{"tag": "img", "img_key": "img_inbound_ok"},
				map[string]any{"tag": "img", "img_key": "img_v3_card_icon_fail"},
				map[string]any{"tag": "button", "text": map[string]string{"tag": "plain_text", "content": "打开面板"}},
				map[string]any{"tag": "markdown", "content": legacyLarkFooterMarkdown},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	got20 := sendP2PCard("evt_in_card_20", "om_in_card_20", card20JSON, nil)
	assertNoMessageGetCall("om_in_card_20")
	for _, want := range []string{"发布完成", "服务 A", "请查看 [变更清单](https://example.com/diff/99)", "耗时：18s", "附件：\n"} {
		if !strings.Contains(got20, want) {
			t.Fatalf("Card 2.0 inbound missing %q:\n%s", want, got20)
		}
	}
	for _, bad := range []string{"打开面板", legacyCalicoHomepageURL, "下载失败", "[飞书 interactive 消息]"} {
		if strings.Contains(got20, bad) {
			t.Fatalf("Card 2.0 inbound should not contain %q:\n%s", bad, got20)
		}
	}

	// 3) Card with HTML <p> wrapper in text is cleaned consistently with post branch.
	cardHTML := `{"elements":[[{"tag":"text","text":"<p>第一段</p><p>第二段</p>"}]]}`
	gotHTML := sendP2PCard("evt_in_card_html", "om_in_card_html", cardHTML, nil)
	if gotHTML != "第一段\n第二段" {
		t.Fatalf("Card HTML cleanup = %q, want %q", gotHTML, "第一段\n第二段")
	}

	// 4) i18n_elements card.
	cardI18n := `{
		"header": {"title": {"tag": "plain_text", "i18n": {"zh_cn": "国际化通知", "en_us": "I18N Notice"}}},
		"i18n_elements": {
			"zh_cn": [{"tag": "div", "text": {"tag": "lark_md", "content": "中文内容 [打开](https://example.com/i18n)"}}],
			"en_us": [{"tag": "div", "text": {"tag": "plain_text", "content": "English only"}}]
		}
	}`
	gotI18n := sendP2PCard("evt_in_card_i18n", "om_in_card_i18n", cardI18n, nil)
	assertNoMessageGetCall("om_in_card_i18n")
	if !strings.Contains(gotI18n, "国际化通知") || !strings.Contains(gotI18n, "中文内容 [打开](https://example.com/i18n)") || strings.Contains(gotI18n, "English only") {
		t.Fatalf("unexpected i18n card inbound:\n%s", gotI18n)
	}

	// 5) Image-only card: downloadable image emits attachment cleanly; non-downloadable falls back to placeholder.
	gotImgOnlyOK := sendP2PCard("evt_in_card_img_ok", "om_in_card_img_ok", `{"elements":[[{"tag":"img","image_key":"img_inbound_only"}]]}`, nil)
	if !strings.HasPrefix(gotImgOnlyOK, "附件：\n") || strings.Contains(gotImgOnlyOK, "[飞书 interactive 消息]") {
		t.Fatalf("unexpected image-only downloadable card:\n%s", gotImgOnlyOK)
	}
	gotImgOnlyFail := sendP2PCard("evt_in_card_img_fail", "om_in_card_img_fail", `{"elements":[[{"tag":"img","image_key":"img_v3_card_icon_fail"}]]}`, nil)
	if gotImgOnlyFail != "[飞书 interactive 消息]" {
		t.Fatalf("image-only non-downloadable card = %q, want [飞书 interactive 消息]", gotImgOnlyFail)
	}

	// 6) Downgraded placeholder WITH title: if GET message also returns downgrade, preserves title and skips placeholder icon.
	downgradedWithTitle := `{"title":"周会纪要","elements":[[{"tag":"img","image_key":"img_v3_downgrade_icon"},{"tag":"text","text":"请升级至最新版本客户端，以查看内容"}]]}`
	ff.mu.Lock()
	ff.messages["om_in_down_still"] = fakeFeishuMessage{
		MessageID: "om_in_down_still",
		MsgType:   "interactive",
		Content:   downgradedWithTitle,
	}
	// 7) Downgraded placeholder WITH title: GET message returns full Card 2.0 payload -> recovers full content & image.
	ff.messages["om_in_down_recover"] = fakeFeishuMessage{
		MessageID: "om_in_down_recover",
		MsgType:   "interactive",
		Content: `{
			"schema": "2.0",
			"header": {"title": {"tag": "plain_text", "content": "周会纪要"}},
			"body": {"elements": [
				{"tag": "markdown", "content": "行动项见 [看板](https://example.com/board)"},
				{"tag": "img", "img_key": "img_inbound_recovered"}
			]}
		}`,
	}
	// 8) Downgraded placeholder WITHOUT title: GET message recovers a downgraded card with title.
	ff.messages["om_in_down_title_recover"] = fakeFeishuMessage{
		MessageID: "om_in_down_title_recover",
		MsgType:   "interactive",
		Content:   `{"title":"审批卡片","elements":[[{"tag":"text","text":"请升级至最新版本客户端，以查看内容"}]]}`,
	}
	// 9) Empty event payload: GET message recovers full card.
	ff.messages["om_in_empty_recover"] = fakeFeishuMessage{
		MessageID: "om_in_empty_recover",
		MsgType:   "interactive",
		Content:   `{"title":"补拉卡片","elements":[[{"tag":"text","text":"通过 GET 恢复正文"}]]}`,
	}
	ff.mu.Unlock()

	gotDownStill := sendP2PCard("evt_in_down_still", "om_in_down_still", downgradedWithTitle, nil)
	if gotDownStill != "[飞书卡片：周会纪要]" {
		t.Fatalf("downgraded card (unrecovered) = %q, want [飞书卡片：周会纪要]", gotDownStill)
	}
	ff.mu.Lock()
	for _, c := range ff.calls {
		if strings.Contains(c.Path, "img_v3_downgrade_icon") {
			ff.mu.Unlock()
			t.Fatalf("downgraded card must never attempt to download placeholder icon: %s", c.Path)
		}
	}
	ff.mu.Unlock()

	gotDownRecover := sendP2PCard("evt_in_down_recover", "om_in_down_recover", downgradedWithTitle, nil)
	for _, want := range []string{"周会纪要", "行动项见 [看板](https://example.com/board)", "附件：\n"} {
		if !strings.Contains(gotDownRecover, want) {
			t.Fatalf("recovered downgraded card missing %q:\n%s", want, gotDownRecover)
		}
	}

	gotDownEnFallback := sendP2PCard("evt_in_down_en", "om_in_down_en_missing", `{"elements":[[{"tag":"text","text":"Please upgrade to the latest version of Lark to view the content."}]]}`, nil)
	if gotDownEnFallback != "[飞书 interactive 消息]" {
		t.Fatalf("English title-less downgraded card = %q, want [飞书 interactive 消息]", gotDownEnFallback)
	}

	gotDownTitleRecover := sendP2PCard("evt_in_down_title_rec", "om_in_down_title_recover", `{"elements":[[{"tag":"text","text":"请升级至最新版本客户端，以查看内容"}]]}`, nil)
	if gotDownTitleRecover != "[飞书卡片：审批卡片]" {
		t.Fatalf("title-recovered downgraded card = %q, want [飞书卡片：审批卡片]", gotDownTitleRecover)
	}

	gotEmptyRecover := sendP2PCard("evt_in_empty_rec", "om_in_empty_recover", `{}`, nil)
	if gotEmptyRecover != "补拉卡片\n通过 GET 恢复正文" {
		t.Fatalf("empty payload recovered via GET = %q, want %q", gotEmptyRecover, "补拉卡片\n通过 GET 恢复正文")
	}

	// 10) Empty / malformed JSON fallback when GET message is unavailable (404).
	for _, badCase := range []struct {
		evID    string
		msgID   string
		content string
	}{
		{"evt_in_empty", "om_in_empty_404", ""},
		{"evt_in_empty_obj", "om_in_empty_obj_404", "{}"},
		{"evt_in_bad_json", "om_in_bad_json_404", "{broken-json"},
	} {
		got := sendP2PCard(badCase.evID, badCase.msgID, badCase.content, nil)
		if got != "[飞书 interactive 消息]" {
			t.Fatalf("%s: got %q, want [飞书 interactive 消息]", badCase.evID, got)
		}
	}
}

func TestFeishuFeedbackGroupInteractiveCardInbound(t *testing.T) {
	t.Parallel()
	_, sp, fa, _, sink := setupFeishuTestHarness(t)
	ctx := context.Background()

	fa.mu.Lock()
	fa.activeCfg.FeedbackChatIDs = []string{"oc_feedback_card_group"}
	fa.mu.Unlock()

	ev := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_fb_card_1"}},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderType: strPtr("user"),
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_colleague_named")},
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_fb_card_1"),
				ChatId:      strPtr("oc_feedback_card_group"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("interactive"),
				Content:     strPtr(`{"title":"用户反馈卡片","elements":[[{"tag":"text","text":"@_user_1 请看 "},{"tag":"a","text":"问题链接","href":"https://example.com/issue/226"}]]}`),
				Mentions: []*larkim.MentionEvent{{
					Key:           strPtr("@_user_1"),
					Id:            &larkim.UserId{OpenId: strPtr("ou_bot_calico")},
					MentionedType: strPtr("bot"),
					Name:          strPtr("Calico Test Bot"),
				}},
			},
		},
	}
	if err := fa.handleMessageReceive(ctx, ev, sink); err != nil {
		t.Fatalf("handleMessageReceive feedback card: %v", err)
	}

	sp.mu.Lock()
	defer sp.mu.Unlock()
	var found *Trigger
	for _, tr := range sp.st.Triggers {
		if tr.Meta[triggerMetaKind] == feishuTriggerGroupFeedback && tr.Ref == "oc_feedback_card_group" {
			found = tr
			break
		}
	}
	if found == nil {
		t.Fatalf("expected group feedback trigger, got %+v", sp.st.Triggers)
	}
	for _, want := range []string{"用户反馈卡片", "请看 [问题链接](https://example.com/issue/226)"} {
		if !strings.Contains(found.Text, want) {
			t.Fatalf("feedback trigger missing %q:\n%s", want, found.Text)
		}
	}
	for _, bad := range []string{"@_user_1", "[飞书 interactive 消息]"} {
		if strings.Contains(found.Text, bad) {
			t.Fatalf("feedback trigger should not contain %q:\n%s", bad, found.Text)
		}
	}
}
