package calico

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	larkcallback "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

type parsedCardDoc struct {
	Schema string `json:"schema"`
	Config struct {
		Summary struct {
			Content string `json:"content"`
		} `json:"summary"`
	} `json:"config"`
	Header map[string]any `json:"header"`
	Body   struct {
		Elements []map[string]any `json:"elements"`
	} `json:"body"`
}

func parseCardDoc(t *testing.T, raw string) parsedCardDoc {
	t.Helper()
	var doc parsedCardDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("unmarshal card json: %v\n%s", err, raw)
	}
	if doc.Schema != "2.0" {
		t.Fatalf("card schema = %q, want 2.0", doc.Schema)
	}
	return doc
}

func cardHeaderTitle(t *testing.T, doc parsedCardDoc) (title, template string) {
	t.Helper()
	titleObj, _ := doc.Header["title"].(map[string]any)
	title, _ = titleObj["content"].(string)
	template, _ = doc.Header["template"].(string)
	return title, template
}

func cardHeaderSubtitle(doc parsedCardDoc) (string, bool) {
	raw, exists := doc.Header["subtitle"]
	if !exists {
		return "", false
	}
	subObj, ok := raw.(map[string]any)
	if !ok {
		return "", true
	}
	tag, _ := subObj["tag"].(string)
	if tag != "plain_text" {
		return "", true
	}
	content, _ := subObj["content"].(string)
	return content, true
}

func TestFeishuCardHeaderTopicVariants(t *testing.T) {
	t.Parallel()
	ownerID := "ou_topic_owner_01"
	wantAt := "<at id=" + ownerID + "></at>"
	link := "http://127.0.0.1:7788/#/calico"

	t.Run("without topic keeps Calico fallback title, omits body-duplicate subtitle, and preserves config.summary", func(t *testing.T) {
		cases := []struct {
			name        string
			entry       Entry
			resolved    string
			wantTit     string
			wantTpl     string
			wantSummary string
		}{
			{"normal", Entry{ID: "e1", Text: "构建完成"}, "", "Calico", "default", "构建完成"},
			{"decision", Entry{ID: "e2", Text: "选哪个？", Options: []string{"A", "B"}}, "", "需要你", "orange", "选哪个？"},
			{"todo", Entry{ID: "e3", Text: "请确认结果", Check: true}, "", "需要你", "orange", "请确认结果"},
			{"blocked", Entry{ID: "e4", Text: "等待批准", Tone: "blocked"}, "", "需要你", "orange", "等待批准"},
			{"error", Entry{ID: "e5", Text: "测试失败", Tone: "error"}, "", "出错了", "red", "测试失败"},
			{"resolved", Entry{ID: "e6", Text: "选哪个？", Options: []string{"A"}}, "已选择：A", "已处理", "grey", "选哪个？"},
		}
		for _, tc := range cases {
			raw, err := marshalCardJSON(buildFeishuEntryCardWithMention(&tc.entry, link, tc.resolved, ownerID))
			if err != nil {
				t.Fatalf("%s: marshal: %v", tc.name, err)
			}
			doc := parseCardDoc(t, raw)
			gotTit, gotTpl := cardHeaderTitle(t, doc)
			if gotTit != tc.wantTit || gotTpl != tc.wantTpl {
				t.Fatalf("%s: header=(%q, %q), want (%q, %q)", tc.name, gotTit, gotTpl, tc.wantTit, tc.wantTpl)
			}
			if sub, has := cardHeaderSubtitle(doc); has {
				t.Fatalf("%s: subtitle=(%q, %v), want omitted", tc.name, sub, has)
			}
			if doc.Config.Summary.Content != tc.wantSummary {
				t.Fatalf("%s: config.summary.content=%q, want %q", tc.name, doc.Config.Summary.Content, tc.wantSummary)
			}
		}
	})

	t.Run("with topic promotes topic on default card, merges topic with status on status cards, and omits duplicate subtitle", func(t *testing.T) {
		const topic = "版本发版评审"
		cases := []struct {
			name        string
			entry       Entry
			resolved    string
			wantTit     string
			wantTpl     string
			wantSummary string
			wantMention bool
			wantAction  string
		}{
			{"normal", Entry{ID: "e1", Text: "构建完成", Topic: topic}, "", topic, "default", "构建完成", false, ""},
			{"decision", Entry{ID: "e2", Text: "是否切灰度？", Options: []string{"切 10%", "暂缓"}, Topic: topic}, "", topic + " · 需要你", "orange", "是否切灰度？", true, "pick_opt"},
			{"todo", Entry{ID: "e3", Text: "请核对回滚脚本", Check: true, Topic: topic}, "", topic + " · 需要你", "orange", "请核对回滚脚本", true, "ack"},
			{"blocked", Entry{ID: "e4", Text: "等待批准执行", Tone: "blocked", Topic: topic}, "", topic + " · 需要你", "orange", "等待批准执行", true, ""},
			{"error", Entry{ID: "e5", Text: "发布校验失败", Tone: "error", Topic: topic}, "", topic + " · 出错了", "red", "发布校验失败", true, ""},
			{"resolved", Entry{ID: "e6", Text: "是否切灰度？", Options: []string{"切 10%"}, Topic: topic}, "已选择：切 10%", topic + " · 已处理", "grey", "是否切灰度？", false, ""},
		}
		for _, tc := range cases {
			raw, err := marshalCardJSON(buildFeishuEntryCardWithMention(&tc.entry, link, tc.resolved, ownerID))
			if err != nil {
				t.Fatalf("%s: marshal: %v", tc.name, err)
			}
			doc := parseCardDoc(t, raw)
			gotTit, gotTpl := cardHeaderTitle(t, doc)
			if gotTit != tc.wantTit || gotTpl != tc.wantTpl {
				t.Fatalf("%s: header=(%q, %q), want (%q, %q)", tc.name, gotTit, gotTpl, tc.wantTit, tc.wantTpl)
			}
			if sub, has := cardHeaderSubtitle(doc); has {
				t.Fatalf("%s: subtitle=(%q, %v), want omitted", tc.name, sub, has)
			}
			if doc.Config.Summary.Content != tc.wantSummary {
				t.Fatalf("%s: config.summary.content=%q, want %q", tc.name, doc.Config.Summary.Content, tc.wantSummary)
			}
			if gotAt := strings.Contains(raw, wantAt); gotAt != tc.wantMention {
				t.Fatalf("%s: hasMention=%v, want %v\n%s", tc.name, gotAt, tc.wantMention, raw)
			}
			if strings.Contains(doc.Config.Summary.Content, "<at") {
				t.Fatalf("%s: summary must stay clean: %q", tc.name, doc.Config.Summary.Content)
			}
			if tc.wantAction != "" && !strings.Contains(raw, `"action":"`+tc.wantAction+`"`) {
				t.Fatalf("%s: missing callback action %q in:\n%s", tc.name, tc.wantAction, raw)
			}
			if tc.resolved != "" && (strings.Contains(raw, `"action":"pick_opt"`) || strings.Contains(raw, `"action":"ack"`)) {
				t.Fatalf("%s: resolved card must remove interactive buttons:\n%s", tc.name, raw)
			}
		}
	})
}

func TestFeishuCardTopicSanitizeClipAndEscape(t *testing.T) {
	t.Parallel()

	t.Run("blank and control-only topics and bodies omit subtitle cleanly", func(t *testing.T) {
		for _, rawVal := range []string{"", "   ", "\n\t\r", "\x00\x1b", "http://[2001:db8::1]:8443"} {
			raw, err := marshalCardJSON(buildFeishuEntryCard(&Entry{ID: "e1", Text: rawVal, Topic: rawVal}, "", ""))
			if err != nil {
				t.Fatalf("marshal(%q): %v", rawVal, err)
			}
			doc := parseCardDoc(t, raw)
			if tit, _ := cardHeaderTitle(t, doc); tit != "Calico" {
				t.Fatalf("rawVal=%q: title = %q, want Calico", rawVal, tit)
			}
			if sub, has := cardHeaderSubtitle(doc); has {
				t.Fatalf("rawVal=%q: expected no subtitle, got %q", rawVal, sub)
			}
		}
	})

	t.Run("whitespace newlines IPv6 and ultra-long rune clipping", func(t *testing.T) {
		if got := feishuCardTopic("  登录\n白屏\t排查\x00  "); got != "登录 白屏 排查" {
			t.Fatalf("whitespace normalize = %q, want %q", got, "登录 白屏 排查")
		}
		if got := feishuCardTopic("节点（http://[2001:db8:1234::1]:8443）排查"); got != "节点排查" {
			t.Fatalf("ipv6 sanitize = %q, want %q", got, "节点排查")
		}

		exact36 := strings.Repeat("测", feishuCardTopicMaxRunes)
		if got := feishuCardTopic(exact36); got != exact36 {
			t.Fatalf("exact 36 runes altered: len=%d got=%q", utf8.RuneCountInString(got), got)
		}

		longCJK := strings.Repeat("话题标题超长测试", 10)
		gotCJK := feishuCardTopic(longCJK)
		if !utf8.ValidString(gotCJK) || utf8.RuneCountInString(gotCJK) != feishuCardTopicMaxRunes || !strings.HasSuffix(gotCJK, "…") {
			t.Fatalf("long CJK clip invalid: runes=%d got=%q", utf8.RuneCountInString(gotCJK), gotCJK)
		}

		longASCII := "Investigate intermittent webhook delivery timeout across worker pool retries"
		gotASCII := feishuCardTopic(longASCII)
		if !utf8.ValidString(gotASCII) || utf8.RuneCountInString(gotASCII) > feishuCardTopicMaxRunes || !strings.HasSuffix(gotASCII, "…") {
			t.Fatalf("long ASCII clip invalid: runes=%d got=%q", utf8.RuneCountInString(gotASCII), gotASCII)
		}
	})

	t.Run("special characters stay JSON-safe in plain_text header and Markdown-escaped in mixed batch body", func(t *testing.T) {
		special := `Fix <tag> & *bold* _it_ [v2] "q" \p`
		raw, err := marshalCardJSON(buildFeishuEntryCard(&Entry{ID: "e_sp", Text: "完成", Topic: special}, "", ""))
		if err != nil {
			t.Fatalf("marshal special topic: %v", err)
		}
		doc := parseCardDoc(t, raw)
		tit, _ := cardHeaderTitle(t, doc)
		wantTitle := `Fix <tag> & bold it [v2] "q" \p`
		if tit != wantTitle {
			t.Fatalf("plain_text title roundtrip = %q, want %q", tit, wantTitle)
		}
		if sub, has := cardHeaderSubtitle(doc); has {
			t.Fatalf("plain_text subtitle = (%q, %v), want omitted", sub, has)
		}
		if doc.Config.Summary.Content != "完成" {
			t.Fatalf("plain_text summary = %q, want 完成", doc.Config.Summary.Content)
		}

		mixedRaw := larkCard([]notice{
			{text: "第一条", topic: special},
			{text: "第二条", topic: "另一个话题"},
		}, "")
		mixedDoc := parseCardDoc(t, mixedRaw)
		mixedTit, _ := cardHeaderTitle(t, mixedDoc)
		if !strings.HasPrefix(mixedTit, "Fix <tag>") {
			t.Fatalf("mixed header title = %q", mixedTit)
		}
		mixedSub, hasMixedSub := cardHeaderSubtitle(mixedDoc)
		if !hasMixedSub || mixedSub != "2 条进展" {
			t.Fatalf("mixed header subtitle = (%q, %v), want (2 条进展, true)", mixedSub, hasMixedSub)
		}
		firstBody, _ := mixedDoc.Body.Elements[0]["content"].(string)
		if strings.Contains(firstBody, "<tag>") || strings.Contains(firstBody, "*bold*") {
			t.Fatalf("mixed batch markdown body must escape special chars in topic:\n%s", firstBody)
		}
		if !strings.Contains(firstBody, "&lt;tag&gt;") || !strings.Contains(firstBody, `\*bold\*`) {
			t.Fatalf("mixed batch markdown body missing escaped topic:\n%s", firstBody)
		}
	})
}

func TestFeishuCardTopicInheritanceAndCallbacks(t *testing.T) {
	t.Parallel()
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	ctx := context.Background()

	ownerID := "ou_allowed_owner"
	fa.mu.Lock()
	fa.lastInbound = feishuRoute{chatID: "oc_p2p_topic", chatType: "p2p", openID: ownerID, at: time.Now()}
	fa.lastP2P = fa.lastInbound
	fa.mu.Unlock()

	// 1) Direct --topic decision card: initial push, pick_opt callback, and idempotent double-click all keep topic.
	optEntry, _ := sp.ReplyWithTopic(mainThread, "灰度发布是否切 10% 流量？", "", []string{"切 10%", "先观望"}, false, nil, SourceMeta{}, false, "灰度发布")
	optCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), optEntry.ID)
	})
	optDoc := parseCardDoc(t, extractCardContent(optCall.Body))
	if tit, tpl := cardHeaderTitle(t, optDoc); tit != "灰度发布 · 需要你" || tpl != "orange" {
		t.Fatalf("opt initial header = (%q, %q), want (灰度发布 · 需要你, orange)", tit, tpl)
	}
	if sub, has := cardHeaderSubtitle(optDoc); has {
		t.Fatalf("opt initial subtitle = (%q, %v), want omitted", sub, has)
	}
	if optDoc.Config.Summary.Content != "灰度发布是否切 10% 流量？" {
		t.Fatalf("opt initial summary = %q, want 灰度发布是否切 10%% 流量？", optDoc.Config.Summary.Content)
	}
	if !strings.Contains(extractCardContent(optCall.Body), "<at id="+ownerID+"></at>") {
		t.Fatalf("opt initial card missing <at> mention")
	}

	pickResp, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_pick_topic_1"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: ownerID},
			Context:  &larkcallback.Context{OpenChatID: "oc_p2p_topic", OpenMessageID: "om_card_1"},
			Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "pick_opt", "entry_id": optEntry.ID, "opt_idx": "0"}},
		},
	}, sink)
	if err != nil || pickResp == nil || pickResp.Card == nil {
		t.Fatalf("handleCardAction pick_opt: resp=%+v err=%v", pickResp, err)
	}
	pickCardRaw, err := marshalCardJSON(pickResp.Card.Data.(map[string]any))
	if err != nil {
		t.Fatalf("marshal pick_opt card: %v", err)
	}
	pickDoc := parseCardDoc(t, pickCardRaw)
	if tit, tpl := cardHeaderTitle(t, pickDoc); tit != "灰度发布 · 已处理" || tpl != "grey" {
		t.Fatalf("pick_opt updated header = (%q, %q), want (灰度发布 · 已处理, grey)", tit, tpl)
	}
	if sub, has := cardHeaderSubtitle(pickDoc); has {
		t.Fatalf("pick_opt updated subtitle = (%q, %v), want omitted", sub, has)
	}
	if strings.Contains(pickCardRaw, "<at") {
		t.Fatalf("pick_opt updated card must not contain <at>:\n%s", pickCardRaw)
	}

	// Double-click idempotent refresh must also preserve the topic.
	dupResp, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_pick_topic_dup"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: ownerID},
			Context:  &larkcallback.Context{OpenChatID: "oc_p2p_topic", OpenMessageID: "om_card_1"},
			Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "pick_opt", "entry_id": optEntry.ID, "opt_idx": "0"}},
		},
	}, sink)
	if err != nil || dupResp == nil || dupResp.Card == nil {
		t.Fatalf("handleCardAction duplicate: resp=%+v err=%v", dupResp, err)
	}
	dupCardRaw, _ := marshalCardJSON(dupResp.Card.Data.(map[string]any))
	dupDoc := parseCardDoc(t, dupCardRaw)
	if tit, tpl := cardHeaderTitle(t, dupDoc); tit != "灰度发布 · 已处理" || tpl != "grey" {
		t.Fatalf("alreadyResolved card header = (%q, %q), want (灰度发布 · 已处理, grey)", tit, tpl)
	}
	if sub, has := cardHeaderSubtitle(dupDoc); has {
		t.Fatalf("alreadyResolved card subtitle = (%q, %v), want omitted", sub, has)
	}

	// 2) Inherited topic via multi-hop Re.Entry chain on a --check todo card:
	//    stored Entry.Topic stays empty, initial card + ack callback both show inherited topic.
	sp.mu.Lock()
	rootUser := sp.addEntryLocked("user", mainThread, "排查登录白屏问题", "", "")
	rootUser.Topic = "登录白屏排查"
	followUser := sp.addEntryReLocked("user", mainThread, "顺便看下刷新令牌", "", "", &Quote{Entry: rootUser.ID, Who: "你", Text: "排查登录白屏问题"})
	sp.mu.Unlock()

	chkEntry, _ := sp.ReplyWithTopic(mainThread, "已补齐空态兜底，请确认线上现象。", followUser.ID, nil, true, nil, SourceMeta{}, false, "")
	if chkEntry.Topic != "" {
		t.Fatalf("inherited reply must not mutate stored Entry.Topic, got %q", chkEntry.Topic)
	}
	chkCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), chkEntry.ID)
	})
	chkDoc := parseCardDoc(t, extractCardContent(chkCall.Body))
	if tit, tpl := cardHeaderTitle(t, chkDoc); tit != "登录白屏排查 · 需要你" || tpl != "orange" {
		t.Fatalf("inherited --check card header = (%q, %q), want (登录白屏排查 · 需要你, orange)", tit, tpl)
	}
	if sub, has := cardHeaderSubtitle(chkDoc); has {
		t.Fatalf("inherited --check card subtitle = (%q, %v), want omitted", sub, has)
	}

	ackResp, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_ack_topic_1"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: ownerID},
			Context:  &larkcallback.Context{OpenChatID: "oc_p2p_topic", OpenMessageID: "om_card_2"},
			Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "ack", "entry_id": chkEntry.ID}},
		},
	}, sink)
	if err != nil || ackResp == nil || ackResp.Card == nil {
		t.Fatalf("handleCardAction ack: resp=%+v err=%v", ackResp, err)
	}
	ackCardRaw, _ := marshalCardJSON(ackResp.Card.Data.(map[string]any))
	ackDoc := parseCardDoc(t, ackCardRaw)
	if tit, tpl := cardHeaderTitle(t, ackDoc); tit != "登录白屏排查 · 已处理" || tpl != "grey" {
		t.Fatalf("ack updated header = (%q, %q), want (登录白屏排查 · 已处理, grey)", tit, tpl)
	}
	if sub, has := cardHeaderSubtitle(ackDoc); has {
		t.Fatalf("ack updated subtitle = (%q, %v), want omitted", sub, has)
	}

	// 3) Inherited topic via Worker.Topic and Worker.OriginEntry (without --topic on reply).
	sp.mu.Lock()
	sp.st.Workers["wk-pipeline"] = &Worker{Name: "wk-pipeline", Thread: mainThread, Kind: "claude", Status: "done", Topic: "流水线巡检"}
	origForWorker := sp.addEntryLocked("user", mainThread, "查下构建缓存", "", "")
	origForWorker.Topic = "构建缓存优化"
	sp.st.Workers["wk-origin"] = &Worker{Name: "wk-origin", Thread: mainThread, Kind: "claude", Status: "done", OriginEntry: origForWorker.ID}
	sp.mu.Unlock()

	if err := sp.Report("wk-pipeline", "流水线全部绿灯。"); err != nil {
		t.Fatalf("Report wk-pipeline: %v", err)
	}
	sp.mu.Lock()
	trigPipe := sp.st.Triggers[len(sp.st.Triggers)-1].ID
	sp.mu.Unlock()
	repPipe, _ := sp.ReplyWithTopic(mainThread, "流水线巡检完成，无异常。", "#"+trigPipe, nil, false, nil, SourceMeta{}, false, "")
	if repPipe.Topic != "" {
		t.Fatalf("worker-inherited reply must keep stored Topic empty, got %q", repPipe.Topic)
	}
	pipeCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), "流水线巡检完成，无异常。")
	})
	pipeDoc := parseCardDoc(t, extractCardContent(pipeCall.Body))
	if tit, tpl := cardHeaderTitle(t, pipeDoc); tit != "流水线巡检" || tpl != "default" {
		t.Fatalf("worker topic card header = (%q, %q), want (流水线巡检, default)", tit, tpl)
	}
	if sub, has := cardHeaderSubtitle(pipeDoc); has {
		t.Fatalf("worker topic card subtitle = (%q, %v), want omitted", sub, has)
	}

	if err := sp.Report("wk-origin", "缓存命中率提升至 92%。"); err != nil {
		t.Fatalf("Report wk-origin: %v", err)
	}
	sp.mu.Lock()
	trigOrig := sp.st.Triggers[len(sp.st.Triggers)-1].ID
	sp.mu.Unlock()
	_, _ = sp.ReplyWithTopic(mainThread, "缓存优化已生效，命中率 92%。", "#"+trigOrig, nil, false, nil, SourceMeta{}, false, "")
	origCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), "命中率 92%")
	})
	origDoc := parseCardDoc(t, extractCardContent(origCall.Body))
	if tit, tpl := cardHeaderTitle(t, origDoc); tit != "构建缓存优化" || tpl != "default" {
		t.Fatalf("worker origin fallback header = (%q, %q), want (构建缓存优化, default)", tit, tpl)
	}
	if sub, has := cardHeaderSubtitle(origDoc); has {
		t.Fatalf("worker origin fallback card subtitle = (%q, %v), want omitted", sub, has)
	}

	// 4) Topic pivot: closer explicit topic overrides older ancestor topic.
	sp.mu.Lock()
	pivotChild := sp.addEntryReLocked("calico", mainThread, "这里顺手开一个新话题。", "", "", &Quote{Entry: rootUser.ID, Who: "你", Text: "排查登录白屏问题"})
	pivotChild.Topic = "监控指标收敛"
	sp.mu.Unlock()
	_, _ = sp.ReplyWithTopic(mainThread, "监控指标已收敛完成。", pivotChild.ID, nil, false, nil, SourceMeta{}, false, "")
	pivotCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), "监控指标已收敛完成。")
	})
	pivotDoc := parseCardDoc(t, extractCardContent(pivotCall.Body))
	if tit, tpl := cardHeaderTitle(t, pivotDoc); tit != "监控指标收敛" || tpl != "default" {
		t.Fatalf("pivoted topic header = (%q, %q), want (监控指标收敛, default)", tit, tpl)
	}
	if sub, has := cardHeaderSubtitle(pivotDoc); has {
		t.Fatalf("pivoted topic subtitle = (%q, %v), want omitted", sub, has)
	}

	// 5) Web-side SyncResolved (PATCH) preserves inherited topic in patched card header.
	webOpt, _ := sp.ReplyWithTopic(mainThread, "是否顺手清理旧缓存键？", followUser.ID, []string{"清理", "保留"}, false, nil, SourceMeta{}, false, "")
	ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), webOpt.ID)
	})
	var extID string
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if rec, _ := getIntegrationMessage(sp.db, webOpt.ID, feishuKind); rec != nil && rec.ExternalID != "" {
			extID = rec.ExternalID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if extID == "" {
		t.Fatalf("integration message mapping not persisted for %s", webOpt.ID)
	}
	sp.integrations.SyncResolved(ctx, webOpt.ID, "已在网页端选择：清理", "")
	patchCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPatch && c.Path == "/open-apis/im/v1/messages/"+extID
	})
	patchDoc := parseCardDoc(t, extractCardContent(patchCall.Body))
	if tit, tpl := cardHeaderTitle(t, patchDoc); tit != "登录白屏排查 · 已处理" || tpl != "grey" {
		t.Fatalf("SyncResolved patched header = (%q, %q), want (登录白屏排查 · 已处理, grey)", tit, tpl)
	}
	if sub, has := cardHeaderSubtitle(patchDoc); has {
		t.Fatalf("SyncResolved patched subtitle = (%q, %v), want omitted", sub, has)
	}

	// 6) Cycle safety in Re.Entry chain returns empty cleanly.
	sp.mu.Lock()
	cycA := &Entry{ID: "e_cyc_a", Role: "user", Thread: mainThread, Text: "A", Re: &Quote{Entry: "e_cyc_b"}}
	cycB := &Entry{ID: "e_cyc_b", Role: "calico", Thread: mainThread, Text: "B", Re: &Quote{Entry: "e_cyc_a"}}
	sp.st.Entries = append(sp.st.Entries, cycA, cycB)
	gotCycle := sp.effectiveEntryTopicDisplayLocked(cycA)
	sp.mu.Unlock()
	if gotCycle != "" {
		t.Fatalf("cyclic untagged chain = %q, want empty", gotCycle)
	}
}

func TestLarkCardAndSendNoticesTopicDisplay(t *testing.T) {
	ownerID := "ou_allowed_owner"

	t.Run("larkCard single and same-topic batch avoid body duplication", func(t *testing.T) {
		single := parseCardDoc(t, larkCard([]notice{{text: "任务完成了", topic: "发布巡检"}}, ""))
		if tit, tpl := cardHeaderTitle(t, single); tit != "发布巡检" || tpl != "default" {
			t.Fatalf("single notice header = (%q, %q), want (发布巡检, default)", tit, tpl)
		}
		if sub, has := cardHeaderSubtitle(single); has {
			t.Fatalf("single notice subtitle = (%q, %v), want omitted", sub, has)
		}
		if single.Config.Summary.Content != "任务完成了" {
			t.Fatalf("single notice summary = %q, want 任务完成了", single.Config.Summary.Content)
		}
		if body, _ := single.Body.Elements[0]["content"].(string); strings.Contains(body, "发布巡检") {
			t.Fatalf("single notice body should not duplicate header topic:\n%s", body)
		}

		sameBatchRaw := buildFeishuNoticesCard([]notice{
			{text: "步骤一完成", topic: "Auth Fix"},
			{tone: "error", text: "步骤二超时", topic: "auth fix"},
		}, "", ownerID)
		sameBatch := parseCardDoc(t, sameBatchRaw)
		if tit, tpl := cardHeaderTitle(t, sameBatch); tit != "Auth Fix · 出错了" || tpl != "red" {
			t.Fatalf("same-topic batch header = (%q, %q), want (Auth Fix · 出错了, red)", tit, tpl)
		}
		if sub, has := cardHeaderSubtitle(sameBatch); !has || sub != "出错（1 项）" {
			t.Fatalf("same-topic batch subtitle = (%q, %v), want (出错（1 项）, true)", sub, has)
		}
		if strings.Count(sameBatchRaw, "<at id="+ownerID+"></at>") != 1 {
			t.Fatalf("same-topic error batch must mention owner once:\n%s", sameBatchRaw)
		}
		if body0, _ := sameBatch.Body.Elements[0]["content"].(string); strings.Contains(body0, "Auth Fix") {
			t.Fatalf("same-topic batch should not repeat topic per item:\n%s", body0)
		}
	})

	t.Run("larkCard mixed-topic batch summarizes subtitle and labels tagged items", func(t *testing.T) {
		raw := buildFeishuNoticesCard([]notice{
			{text: "前端打包完成", topic: "发版上线"},
			{tone: "blocked", text: "等待确认权限", topic: "数据库迁移"},
			{text: "顺带一条无话题提醒"},
		}, "", ownerID)
		doc := parseCardDoc(t, raw)
		if tit, tpl := cardHeaderTitle(t, doc); tit != "发版上线、数据库迁移等 · 需要你" || tpl != "orange" {
			t.Fatalf("mixed-topic header = (%q, %q), want (发版上线、数据库迁移等 · 需要你, orange)", tit, tpl)
		}
		if sub, has := cardHeaderSubtitle(doc); !has || sub != "待你拍板（1 项）" {
			t.Fatalf("mixed-topic subtitle = (%q, %v), want (待你拍板（1 项）, true)", sub, has)
		}
		if strings.Count(raw, "<at id="+ownerID+"></at>") != 1 {
			t.Fatalf("mixed-topic actionable batch must mention owner once:\n%s", raw)
		}
		b0, _ := doc.Body.Elements[0]["content"].(string)
		b2, _ := doc.Body.Elements[2]["content"].(string)
		b4, _ := doc.Body.Elements[4]["content"].(string)
		if !strings.Contains(b0, "<font color='grey'>发版上线</font>") {
			t.Fatalf("item 0 missing topic caption:\n%s", b0)
		}
		if !strings.Contains(b2, "**Calico · 需要你** · <font color='grey'>数据库迁移</font>") {
			t.Fatalf("item 1 missing combined label + topic:\n%s", b2)
		}
		if strings.Contains(b4, "发版上线") || strings.Contains(b4, "数据库迁移") {
			t.Fatalf("untagged item 2 must not be labeled with another topic:\n%s", b4)
		}
	})

	t.Run("SendNotices enriches inherited topics for both single interactive and away batch cards", func(t *testing.T) {
		_, sp, fa, ff, _ := setupFeishuTestHarness(t)
		ctx := context.Background()

		sp.mu.Lock()
		parent := sp.addEntryLocked("user", mainThread, "排查队列积压", "", "")
		parent.Topic = "队列积压排查"
		awayPlain := sp.addEntryReLocked("calico", mainThread, "积压已清零，吞吐恢复。", "", "", &Quote{Entry: parent.ID, Who: "你", Text: "排查队列积压"})
		awayCheck := sp.addEntryReplyLocked("calico", mainThread, "告警阈值已放宽，请复核。", "", "", &Quote{Entry: parent.ID, Who: "你", Text: "排查队列积压"}, nil, true)
		sp.mu.Unlock()

		// Non-interactive single notice with empty notice.topic -> enriched via entryID inheritance.
		if err := fa.SendNotices(ctx, []notice{{entryID: awayPlain.ID, text: awayPlain.Text}}, "http://127.0.0.1:7788"); err != nil {
			t.Fatalf("SendNotices plain: %v", err)
		}
		plainCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
			return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), "积压已清零")
		})
		plainDoc := parseCardDoc(t, extractCardContent(plainCall.Body))
		if tit, tpl := cardHeaderTitle(t, plainDoc); tit != "队列积压排查" || tpl != "default" {
			t.Fatalf("SendNotices plain inherited header = (%q, %q), want (队列积压排查, default)", tit, tpl)
		}
		if sub, has := cardHeaderSubtitle(plainDoc); has {
			t.Fatalf("SendNotices plain inherited subtitle = (%q, %v), want omitted", sub, has)
		}
		if plainDoc.Config.Summary.Content != "积压已清零，吞吐恢复。" {
			t.Fatalf("SendNotices plain summary = %q, want 积压已清零，吞吐恢复。", plainDoc.Config.Summary.Content)
		}

		// Single interactive (--check) notice -> routes through SendReply with inherited topic + ack button.
		if err := fa.SendNotices(ctx, []notice{{entryID: awayCheck.ID, text: awayCheck.Text, check: true}}, "http://127.0.0.1:7788"); err != nil {
			t.Fatalf("SendNotices check: %v", err)
		}
		chkCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
			return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), awayCheck.ID)
		})
		chkDoc := parseCardDoc(t, extractCardContent(chkCall.Body))
		if tit, tpl := cardHeaderTitle(t, chkDoc); tit != "队列积压排查 · 需要你" || tpl != "orange" {
			t.Fatalf("SendNotices interactive header = (%q, %q), want (队列积压排查 · 需要你, orange)", tit, tpl)
		}
		if sub, has := cardHeaderSubtitle(chkDoc); has {
			t.Fatalf("SendNotices interactive inherited subtitle = (%q, %v), want omitted", sub, has)
		}
		if chkDoc.Config.Summary.Content != "告警阈值已放宽，请复核。" {
			t.Fatalf("SendNotices interactive summary = %q, want 告警阈值已放宽，请复核。", chkDoc.Config.Summary.Content)
		}
	})

	t.Run("SendNotices split batches recompute topic counts, worker labels, and independent @mention discipline", func(t *testing.T) {
		_, sp, fa, ff, _ := setupFeishuTestHarness(t)
		ctx := context.Background()

		sp.mu.Lock()
		pDeploy := sp.addEntryLocked("user", mainThread, "盯着今天发版", "", "")
		pDeploy.Topic = "部署上线"
		plainA1 := sp.addEntryReLocked("calico", mainThread, "镜像构建完成", "", "", &Quote{Entry: pDeploy.ID, Who: "你", Text: "盯着今天发版"})
		plainA2 := sp.addEntryReLocked("calico", mainThread, "预发冒烟通过", "", "", &Quote{Entry: pDeploy.ID, Who: "你", Text: "盯着今天发版"})

		optB := sp.addEntryReplyLocked("calico", mainThread, "是否放行生产权限变更？", "", "", nil, []string{"放行", "拒绝"}, false)
		optB.Topic = "权限审批"
		optB.feishuWorkerLabel = "鉴权助手"

		fyiOpt := sp.addEntryReplyLocked("calico", mainThread, "收到协作者变更知会，是否顺手记入笔记？", "", "", nil, []string{"记进笔记", "忽略"}, false)
		fyiOpt.Topic = "接口变更"
		fyiOpt.suppressFeishuMention = true

		plainC := sp.addEntryLocked("calico", mainThread, "日志采集恢复正常", "", "")
		plainC.Topic = "日志排查"
		blockedD := sp.addEntryLocked("event", mainThread, "归档脚本等待手动确认磁盘空间", "", "blocked")
		blockedD.Topic = "日志排查"
		sp.mu.Unlock()

		batch := []notice{
			{entryID: plainA1.ID, text: plainA1.Text},
			{entryID: plainA2.ID, text: plainA2.Text},
			{entryID: optB.ID, text: optB.Text, options: optB.Options},
			{entryID: fyiOpt.ID, text: fyiOpt.Text, options: fyiOpt.Options, suppressMention: true},
			{entryID: plainC.ID, text: plainC.Text},
			{entryID: blockedD.ID, tone: "blocked", text: blockedD.Text},
		}
		if err := fa.SendNotices(ctx, batch, "http://127.0.0.1:7788"); err != nil {
			t.Fatalf("SendNotices(topic+mention split): %v", err)
		}

		posts := postMessageCalls(ff)
		if len(posts) != 4 {
			t.Fatalf("split batch POST count = %d, want 4 ([plainA1,plainA2], optB, fyiOpt, [plainC,blockedD]); calls=%+v", len(posts), posts)
		}

		// 1) [plainA1, plainA2]: inherited topic "部署上线", subtitle counts ONLY these 2 items, NO <at>.
		raw1 := extractCardContent(posts[0].Body)
		doc1 := parseCardDoc(t, raw1)
		if tit, tpl := cardHeaderTitle(t, doc1); tit != "部署上线" || tpl != "default" {
			t.Fatalf("card 1 header = (%q, %q), want (部署上线, default)", tit, tpl)
		}
		if sub, has := cardHeaderSubtitle(doc1); !has || sub != "2 条进展" {
			t.Fatalf("card 1 subtitle = (%q, %v), want (2 条进展, true)", sub, has)
		}
		if strings.Contains(raw1, "<at") {
			t.Fatalf("normal progress summary card 1 must NOT contain <at>:\n%s", raw1)
		}

		// 2) optB: native interactive card with topic "权限审批 · 需要你", worker subtitle "鉴权助手", and owner <at>.
		raw2 := extractCardContent(posts[1].Body)
		doc2 := parseCardDoc(t, raw2)
		if tit, tpl := cardHeaderTitle(t, doc2); tit != "权限审批 · 需要你" || tpl != "orange" {
			t.Fatalf("card 2 header = (%q, %q), want (权限审批 · 需要你, orange)", tit, tpl)
		}
		if sub, has := cardHeaderSubtitle(doc2); !has || sub != "鉴权助手" {
			t.Fatalf("card 2 subtitle = (%q, %v), want (鉴权助手, true)", sub, has)
		}
		if strings.Count(raw2, "<at id="+ownerID+"></at>") != 1 || !strings.Contains(raw2, `"action":"pick_opt"`) {
			t.Fatalf("card 2 must keep owner <at> and pick_opt buttons:\n%s", raw2)
		}

		// 3) fyiOpt: native interactive card KEEPING buttons while honoring suppressMention (NO <at>).
		raw3 := extractCardContent(posts[2].Body)
		doc3 := parseCardDoc(t, raw3)
		if tit, tpl := cardHeaderTitle(t, doc3); tit != "接口变更 · 需要你" || tpl != "orange" {
			t.Fatalf("card 3 header = (%q, %q), want (接口变更 · 需要你, orange)", tit, tpl)
		}
		if strings.Contains(raw3, "<at") {
			t.Fatalf("FYI interactive card 3 must suppress <at>:\n%s", raw3)
		}
		if !strings.Contains(raw3, `"action":"pick_opt"`) || !strings.Contains(raw3, "记进笔记") {
			t.Fatalf("FYI interactive card 3 must preserve callback buttons:\n%s", raw3)
		}

		// 4) [plainC, blockedD]: same-topic summary with 1 blocked item -> orange header, subtitle "待你拍板（1 项）", <at> once.
		raw4 := extractCardContent(posts[3].Body)
		doc4 := parseCardDoc(t, raw4)
		if tit, tpl := cardHeaderTitle(t, doc4); tit != "日志排查 · 需要你" || tpl != "orange" {
			t.Fatalf("card 4 header = (%q, %q), want (日志排查 · 需要你, orange)", tit, tpl)
		}
		if sub, has := cardHeaderSubtitle(doc4); !has || sub != "待你拍板（1 项）" {
			t.Fatalf("card 4 subtitle = (%q, %v), want (待你拍板（1 项）, true)", sub, has)
		}
		if strings.Count(raw4, "<at id="+ownerID+"></at>") != 1 {
			t.Fatalf("blocked summary card 4 must mention owner exactly once:\n%s", raw4)
		}
	})
}
