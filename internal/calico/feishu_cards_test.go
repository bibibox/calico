package calico

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	larkcallback "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

type recordingFeishuCardSink struct {
	events []HumanEvent
}

func (s *recordingFeishuCardSink) EmitHuman(_ context.Context, ev HumanEvent) error {
	s.events = append(s.events, ev)
	return nil
}

func (s *recordingFeishuCardSink) EmitEvent(_ context.Context, _ ExternalEvent) (bool, error) {
	return true, nil
}

func (s *recordingFeishuCardSink) ReportHealth(_ HealthState, _ string) {}

type parsedFeishuCard struct {
	Schema string `json:"schema"`
	Body   struct {
		Elements []map[string]any `json:"elements"`
	} `json:"body"`
}

func decodeFeishuCardForTest(t *testing.T, card map[string]any) (string, parsedFeishuCard) {
	t.Helper()
	raw, err := marshalCardJSON(card)
	if err != nil {
		t.Fatalf("marshalCardJSON: %v", err)
	}
	var doc parsedFeishuCard
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatalf("unmarshal card JSON: %v\n%s", err, raw)
	}
	return raw, doc
}

func extractPickOptButtons(els []map[string]any) []map[string]any {
	var out []map[string]any
	for _, el := range els {
		if el["tag"] != "button" {
			continue
		}
		behaviors, _ := el["behaviors"].([]any)
		for _, b := range behaviors {
			bm, _ := b.(map[string]any)
			if bm["type"] != "callback" {
				continue
			}
			val, _ := bm["value"].(map[string]any)
			if val["action"] == "pick_opt" {
				out = append(out, el)
				break
			}
		}
	}
	return out
}

func TestFeishuCardShortOptionsStayMinimal(t *testing.T) {
	t.Parallel()

	boundary14CJK := strings.Repeat("批", 14) // display width = 28 == feishuOptionLongDisplayWidth
	entry := &Entry{
		ID:      "e_short_opts",
		Text:    "请确认是否执行本次发布？",
		Options: []string{"立即执行", boundary14CJK, "暂缓"},
	}

	raw, doc := decodeFeishuCardForTest(t, buildFeishuEntryCardWithMention(entry, "http://127.0.0.1:7788/#/calico", "", "ou_owner_1"))
	if doc.Schema != "2.0" {
		t.Fatalf("schema = %q, want 2.0", doc.Schema)
	}
	if strings.Contains(raw, "**选项说明**") {
		t.Fatalf("short options should not add redundant option legend block:\n%s", raw)
	}
	body0, _ := doc.Body.Elements[0]["content"].(string)
	if !strings.Contains(body0, "<at id=ou_owner_1></at>") {
		t.Fatalf("missing push mention tag in body[0]: %q", body0)
	}

	btns := extractPickOptButtons(doc.Body.Elements)
	if len(btns) != 3 {
		t.Fatalf("pick_opt buttons = %d, want 3", len(btns))
	}
	wantLabels := []string{"立即执行", boundary14CJK, "暂缓"}
	for i, btn := range btns {
		if btn["width"] != "fill" {
			t.Fatalf("btn[%d] width = %v, want fill", i, btn["width"])
		}
		txt, _ := btn["text"].(map[string]any)["content"].(string)
		if txt != wantLabels[i] {
			t.Fatalf("btn[%d] text = %q, want %q", i, txt, wantLabels[i])
		}
		val := btn["behaviors"].([]any)[0].(map[string]any)["value"].(map[string]any)
		if val["entry_id"] != entry.ID || val["opt_idx"] != fmt.Sprintf("%d", i) {
			t.Fatalf("btn[%d] callback value = %#v", i, val)
		}
	}

	// Resolved card removes buttons and mention cleanly.
	resolvedRaw, resolvedDoc := decodeFeishuCardForTest(t, buildFeishuEntryCardWithMention(entry, "http://127.0.0.1:7788/#/calico", "已选择：立即执行", "ou_owner_1"))
	if strings.Contains(resolvedRaw, "<at ") {
		t.Fatalf("resolved card must omit <at>: %s", resolvedRaw)
	}
	if got := extractPickOptButtons(resolvedDoc.Body.Elements); len(got) != 0 {
		t.Fatalf("resolved card must have 0 pick_opt buttons, got %d", len(got))
	}
}

func TestFeishuCardLongOptionsBodyListCompactButtonsAndCallbackParity(t *testing.T) {
	t.Parallel()

	longCN := "先按样例表跑完增量核验，确认字段完整且无回归后再切全量回刷并同步更新文档与监控指标"
	longEN := "Approve rollout to 10 percent canary traffic and watch error rate for 24 hours before full promotion"
	shortOpt := "暂缓"
	prefixedOpt := "4. 先只跑离线校验脚本并在测试环境观察两小时再决定是否上线"
	decimalOpt := "5.5 倍扩容方案并开启自动降级与熔断保护阈值校验"
	specialOpt := "确认发送 <tag> & *bold* _it_ [v2] 到目标通道（附回滚说明）"

	opts := []string{longCN, longEN, shortOpt, prefixedOpt, decimalOpt, specialOpt}
	entry := &Entry{
		ID:      "e_long_opts",
		Text:    "请拍板下一步发布策略：",
		Options: opts,
	}

	raw, doc := decodeFeishuCardForTest(t, buildFeishuEntryCardWithMention(entry, "http://127.0.0.1:7788/#/calico", "", "ou_owner_1"))
	body0, _ := doc.Body.Elements[0]["content"].(string)
	if !strings.Contains(body0, "<at id=ou_owner_1></at>") {
		t.Fatalf("missing push mention tag in body[0]: %q", body0)
	}

	// Element[1] must be the dedicated numbered options legend with complete escaped text.
	if len(doc.Body.Elements) < 2 || doc.Body.Elements[1]["tag"] != "markdown" {
		t.Fatalf("expected markdown option legend at elements[1], got %#v", doc.Body.Elements)
	}
	legend, _ := doc.Body.Elements[1]["content"].(string)
	if !strings.HasPrefix(legend, "**选项说明**\n") {
		t.Fatalf("legend header mismatch: %q", legend)
	}
	for i, opt := range opts {
		wantLine := fmt.Sprintf("**%d.** %s", i+1, larkEscape(opt))
		if !strings.Contains(legend, wantLine) {
			t.Fatalf("legend missing full option %d:\nwant substring: %q\nfull legend:\n%s", i+1, wantLine, legend)
		}
	}
	if strings.Contains(legend, "<tag>") {
		t.Fatalf("legend leaked unescaped HTML tag:\n%s", legend)
	}

	// Buttons must be fill-width, numbered 1..N, compact on mobile, and keep exact pick_opt callbacks.
	btns := extractPickOptButtons(doc.Body.Elements)
	if len(btns) != len(opts) {
		t.Fatalf("pick_opt buttons = %d, want %d", len(btns), len(opts))
	}
	for i, btn := range btns {
		if btn["width"] != "fill" {
			t.Fatalf("btn[%d] width = %v, want fill", i, btn["width"])
		}
		txt, _ := btn["text"].(map[string]any)["content"].(string)
		if !utf8.ValidString(txt) {
			t.Fatalf("btn[%d] text invalid UTF-8: %q", i, txt)
		}
		wantPrefix := fmt.Sprintf("%d. ", i+1)
		if !strings.HasPrefix(txt, wantPrefix) {
			t.Fatalf("btn[%d] text = %q, want prefix %q", i, txt, wantPrefix)
		}
		if w := feishuDisplayWidth(txt); w > feishuOptionCompactBtnWidth {
			t.Fatalf("btn[%d] text %q display width = %d > %d", i, txt, w, feishuOptionCompactBtnWidth)
		}
		val := btn["behaviors"].([]any)[0].(map[string]any)["value"].(map[string]any)
		if val["action"] != "pick_opt" || val["entry_id"] != entry.ID || val["opt_idx"] != fmt.Sprintf("%d", i) {
			t.Fatalf("btn[%d] callback mismatch: %#v", i, val)
		}
	}
	// Short option in mixed card stays un-ellipsized; already-numbered option avoids "4. 4. "; decimal option preserves "5.5".
	if got := btns[2]["text"].(map[string]any)["content"].(string); got != "3. 暂缓" {
		t.Fatalf("short option in mixed card = %q, want %q", got, "3. 暂缓")
	}
	if got := btns[3]["text"].(map[string]any)["content"].(string); strings.HasPrefix(got, "4. 4.") {
		t.Fatalf("already-numbered option doubled prefix: %q", got)
	}
	if got := btns[4]["text"].(map[string]any)["content"].(string); !strings.HasPrefix(got, "5. 5.5 ") {
		t.Fatalf("decimal option lost version prefix: %q", got)
	}
	if !strings.Contains(raw, `"type":"primary"`) {
		t.Fatalf("first option button should remain primary")
	}

	// Resolved card hides the unresolved option legend and buttons while preserving full picked summary.
	resolvedRaw, resolvedDoc := decodeFeishuCardForTest(t, buildFeishuEntryCardWithMention(entry, "http://127.0.0.1:7788/#/calico", "已选择："+longCN, "ou_owner_1"))
	if strings.Contains(resolvedRaw, "**选项说明**") {
		t.Fatalf("resolved card should omit unresolved option legend:\n%s", resolvedRaw)
	}
	if len(extractPickOptButtons(resolvedDoc.Body.Elements)) != 0 {
		t.Fatalf("resolved card must remove pick_opt buttons")
	}
	if !strings.Contains(resolvedRaw, longCN) {
		t.Fatalf("resolved card missing full picked option text")
	}

	// End-to-end callback parity: clicking button index 0 resolves to the FULL original long option text.
	sp, _, _ := newPendingTestEnv(t)
	created, _ := sp.Reply(mainThread, entry.Text, "", opts, false)
	fa := newFeishuAdapter(sp, nil)
	fa.mu.Lock()
	fa.activeCfg = FeishuConfig{AppID: "cli_test", AllowOpenIDs: []string{"ou_owner_1"}}
	fa.mu.Unlock()
	sink := &recordingFeishuCardSink{}
	resp, err := fa.handleCardAction(context.Background(), &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_long_opt_pick_0"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_owner_1"},
			Context:  &larkcallback.Context{OpenChatID: "oc_chat_1", OpenMessageID: "om_msg_1"},
			Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "pick_opt", "entry_id": created.ID, "opt_idx": "0"}},
		},
	}, sink)
	if err != nil {
		t.Fatalf("handleCardAction pick_opt: %v", err)
	}
	if resp == nil || resp.Toast == nil || resp.Toast.Type != "success" || resp.Card == nil {
		t.Fatalf("unexpected callback response: %+v", resp)
	}
	if len(sink.events) != 1 || sink.events[0].Text != longCN {
		t.Fatalf("callback emitted text = %+v, want exact full option %q", sink.events, longCN)
	}
}

func TestFeishuCardLongBodyTruncationPreservesContextAndOptions(t *testing.T) {
	t.Parallel()

	t.Run("4500-rune approval body is no longer truncated at legacy 3500 cap", func(t *testing.T) {
		t.Parallel()
		headAnchor := "HEAD_CONTEXT_4500"
		tailAnchor := "TAIL_QUESTION_4500：是否批准立即执行发布？"
		filler := strings.Repeat("审批上下文详情说明。", 440) // 4400 runes
		body := headAnchor + "\n\n" + filler + "\n\n" + tailAnchor

		entry := &Entry{
			ID:      "e_body_4500",
			Text:    body,
			Options: []string{"批准", "暂缓"},
		}
		_, doc := decodeFeishuCardForTest(t, buildFeishuEntryCardWithMention(entry, "http://127.0.0.1:7788/#/calico", "", "ou_owner_1"))
		body0, _ := doc.Body.Elements[0]["content"].(string)
		if !strings.Contains(body0, headAnchor) || !strings.Contains(body0, tailAnchor) {
			t.Fatalf("4500-rune body lost head or tail anchor")
		}
		if strings.Contains(body0, "已省略中间部分内容") {
			t.Fatalf("4500-rune body should not be truncated under %d-rune cap", feishuCardMaxBodyRunes)
		}

		// buildFeishuNoticeCard shares the same higher cap.
		_, noticeDoc := decodeFeishuCardForTest(t, buildFeishuNoticeCard("审批详情", "blue", body, "http://127.0.0.1:7788/#/calico"))
		noticeBody, _ := noticeDoc.Body.Elements[0]["content"].(string)
		if !strings.Contains(noticeBody, headAnchor) || !strings.Contains(noticeBody, tailAnchor) || strings.Contains(noticeBody, "已省略中间部分内容") {
			t.Fatalf("notice card should preserve 4500-rune body verbatim")
		}
	})

	t.Run("extra-long body preserves quote mention head tail and complete long options within 30KB", func(t *testing.T) {
		t.Parallel()
		headAnchor := "APPROVAL_HEAD_BEGIN：本次变更涉及以下核心模块"
		tailAnchor := "APPROVAL_TAIL_END：确认无误后请点击下方对应序号按钮批准执行"
		var lines []string
		lines = append(lines, headAnchor)
		for i := 0; i < 320; i++ {
			lines = append(lines, fmt.Sprintf("- 第 %03d 项变更明细：核验配置字段、索引结构与回滚脚本一致性检查", i+1))
		}
		lines = append(lines, tailAnchor)
		hugeBody := strings.Join(lines, "\n")
		if got := utf8.RuneCountInString(hugeBody); got <= feishuCardMaxBodyRunes {
			t.Fatalf("fixture body runes = %d, want > %d", got, feishuCardMaxBodyRunes)
		}

		maxedOpts := make([]string, maxReplyOptions)
		for i := range maxedOpts {
			maxedOpts[i] = fmt.Sprintf("方案 %d：", i+1) + strings.Repeat("详细执行说明与风险兜底", 20)
		}
		entry := &Entry{
			ID:      "e_huge_body",
			Text:    hugeBody,
			Options: maxedOpts,
			Re:      &Quote{Who: "你", Text: "请给出完整审批单"},
		}

		rawWithLink, docWithLink := decodeFeishuCardForTest(t, buildFeishuEntryCardWithMention(entry, "http://127.0.0.1:7788/#/calico", "", "ou_owner_1"))
		if len(rawWithLink) >= 30*1024 {
			t.Fatalf("worst-case card JSON size = %d bytes, must stay under Feishu 30 KB limit", len(rawWithLink))
		}
		body0, _ := docWithLink.Body.Elements[0]["content"].(string)
		for _, want := range []string{
			"↩",
			"<at id=ou_owner_1></at>",
			headAnchor,
			tailAnchor,
			"已省略中间部分内容，点下方「打开 Calico」查看完整全文",
		} {
			if !strings.Contains(body0, want) {
				t.Fatalf("truncated body[0] missing %q", want)
			}
		}
		if strings.Index(body0, "↩") > strings.Index(body0, "<at id=ou_owner_1></at>") {
			t.Fatalf("quote line must precede mention tag")
		}

		// Complete numbered options survive untouched in elements[1].
		legend, _ := docWithLink.Body.Elements[1]["content"].(string)
		for i, opt := range cleanOptions(maxedOpts) {
			wantLine := fmt.Sprintf("**%d.** %s", i+1, larkEscape(opt))
			if !strings.Contains(legend, wantLine) {
				t.Fatalf("option %d truncated or missing under huge body", i+1)
			}
		}

		// Without link, omission notice omits the "打开 Calico" hint cleanly.
		_, docNoLink := decodeFeishuCardForTest(t, buildFeishuEntryCardWithMention(entry, "", "", "ou_owner_1"))
		bodyNoLink, _ := docNoLink.Body.Elements[0]["content"].(string)
		if !strings.Contains(bodyNoLink, "已省略中间部分内容") || strings.Contains(bodyNoLink, "打开 Calico") {
			t.Fatalf("no-link omission notice mismatch:\n%s", bodyNoLink)
		}
	})

	t.Run("long body cut inside fenced code block and font tag keeps balanced markup", func(t *testing.T) {
		t.Parallel()
		var b strings.Builder
		b.WriteString("审批头部说明\n\n```diff\n")
		for i := 0; i < 240; i++ {
			fmt.Fprintf(&b, "+ line %03d: keep diff payload long enough to cross head and tail boundaries cleanly\n", i)
		}
		b.WriteString("```\n\n<font color='orange'>")
		for i := 0; i < 40; i++ {
			b.WriteString("尾部重点风险确认项，需要人工二次核对。")
		}
		b.WriteString("</font>\n最终问题：是否确认继续？")

		clipped := clipFeishuCardBody(b.String(), 2000, true)
		if !utf8.ValidString(clipped) {
			t.Fatalf("clipped body is not valid UTF-8")
		}
		if !strings.Contains(clipped, "审批头部说明") || !strings.Contains(clipped, "最终问题：是否确认继续？") {
			t.Fatalf("clipped body missing head or tail:\n%s", clipped)
		}
		// Fences must be balanced (even number of ``` lines).
		fenceCount := 0
		for _, ln := range strings.Split(clipped, "\n") {
			if strings.HasPrefix(strings.TrimSpace(ln), "```") {
				fenceCount++
			}
		}
		if fenceCount%2 != 0 {
			t.Fatalf("unbalanced fenced code blocks (count=%d):\n%s", fenceCount, clipped)
		}
		// <font ...> and </font> counts must match outside fences.
		openFonts := strings.Count(clipped, "<font ")
		closeFonts := strings.Count(clipped, "</font>")
		if openFonts != closeFonts {
			t.Fatalf("unbalanced <font> tags: open=%d close=%d\n%s", openFonts, closeFonts, clipped)
		}
	})

	t.Run("exact boundary 6000 vs 6001 runes and single-line mid-tag cut", func(t *testing.T) {
		t.Parallel()
		exact := strings.Repeat("审", feishuCardMaxBodyRunes)
		if got := clipFeishuCardBody(exact, feishuCardMaxBodyRunes, true); got != exact {
			t.Fatalf("exact %d-rune body was unexpectedly modified", feishuCardMaxBodyRunes)
		}

		overOne := "HEAD_6001" + strings.Repeat("正", feishuCardMaxBodyRunes-20) + "TAIL_6001_END"
		if utf8.RuneCountInString(overOne) <= feishuCardMaxBodyRunes {
			t.Fatalf("fixture should exceed %d runes, got %d", feishuCardMaxBodyRunes, utf8.RuneCountInString(overOne))
		}
		gotOver := clipFeishuCardBody(overOne, feishuCardMaxBodyRunes, true)
		if !utf8.ValidString(gotOver) {
			t.Fatalf("over-boundary clipped body invalid UTF-8")
		}
		if !strings.Contains(gotOver, "HEAD_6001") || !strings.Contains(gotOver, "TAIL_6001_END") || !strings.Contains(gotOver, "已省略中间部分内容") {
			t.Fatalf("6001-rune single-line body failed head+tail preservation")
		}

		// Cut falling inside a <font color='orange'> tag on a single line must not emit broken markup.
		midTagSingleLine := strings.Repeat("甲", 1500) + "<font color='orange'>" + strings.Repeat("乙", 495) + "</font>END_OK"
		gotMid := clipFeishuCardBody(midTagSingleLine, 1200, false)
		if !utf8.ValidString(gotMid) || !strings.Contains(gotMid, "END_OK") {
			t.Fatalf("single-line mid-tag cut lost tail: %q", gotMid)
		}
		if strings.Count(gotMid, "<font ") != strings.Count(gotMid, "</font>") {
			t.Fatalf("single-line mid-tag cut unbalanced font tags: open=%d close=%d\n%s",
				strings.Count(gotMid, "<font "), strings.Count(gotMid, "</font>"), gotMid)
		}
	})
}

func extractButtonsByAction(els []map[string]any, wantAction string) []map[string]any {
	var out []map[string]any
	for _, el := range els {
		if el["tag"] != "button" {
			continue
		}
		behaviors, _ := el["behaviors"].([]any)
		for _, b := range behaviors {
			bm, _ := b.(map[string]any)
			if bm["type"] != "callback" {
				continue
			}
			val, _ := bm["value"].(map[string]any)
			if val["action"] == wantAction {
				out = append(out, el)
				break
			}
		}
	}
	return out
}

func extractInlineReplyInputs(els []map[string]any) []map[string]any {
	var out []map[string]any
	for _, el := range els {
		if el["tag"] != "input" {
			continue
		}
		behaviors, _ := el["behaviors"].([]any)
		for _, b := range behaviors {
			bm, _ := b.(map[string]any)
			if bm["type"] != "callback" {
				continue
			}
			val, _ := bm["value"].(map[string]any)
			if val["action"] == "inline_reply" {
				out = append(out, el)
				break
			}
		}
	}
	return out
}

func TestFeishuCardDelegateButtonAndInlineReplyStructure(t *testing.T) {
	t.Parallel()

	t.Run("normal 2+ option card renders lightweight delegate button and compact inline reply input", func(t *testing.T) {
		t.Parallel()
		entry := &Entry{
			ID:      "e_ux_1",
			Role:    "calico",
			Text:    "接口字段命名选哪一种？",
			Options: []string{"保持 camelCase", "统一 snake_case"},
		}
		raw, doc := decodeFeishuCardForTest(t, buildFeishuEntryCardWithOptions(entry, "http://127.0.0.1:7788/#/calico", "", feishuEntryCardOptions{
			mentionOpenID:   "ou_owner_1",
			delegateEnabled: true,
		}))
		if doc.Schema != "2.0" {
			t.Fatalf("schema = %q, want 2.0", doc.Schema)
		}
		if len(raw) >= 30*1024 {
			t.Fatalf("card JSON unexpectedly huge: %d bytes", len(raw))
		}

		pickBtns := extractButtonsByAction(doc.Body.Elements, "pick_opt")
		if len(pickBtns) != 2 {
			t.Fatalf("pick_opt buttons = %d, want 2", len(pickBtns))
		}
		delBtns := extractButtonsByAction(doc.Body.Elements, "delegate")
		if len(delBtns) != 1 {
			t.Fatalf("delegate buttons = %d, want 1\n%s", len(delBtns), raw)
		}
		del := delBtns[0]
		if del["type"] != "text" || del["size"] != "small" {
			t.Fatalf("delegate button must be lightweight secondary text button, got type=%v size=%v", del["type"], del["size"])
		}
		delText, _ := del["text"].(map[string]any)["content"].(string)
		if delText != defaultDelegateDecisionLabelZH {
			t.Fatalf("delegate label = %q, want %q", delText, defaultDelegateDecisionLabelZH)
		}
		delVal := del["behaviors"].([]any)[0].(map[string]any)["value"].(map[string]any)
		if delVal["action"] != "delegate" || delVal["entry_id"] != entry.ID {
			t.Fatalf("delegate callback value = %#v", delVal)
		}

		inputs := extractInlineReplyInputs(doc.Body.Elements)
		if len(inputs) != 1 {
			t.Fatalf("inline_reply inputs = %d, want 1\n%s", len(inputs), raw)
		}
		inp := inputs[0]
		if inp["name"] != feishuInlineReplyInputName || inp["width"] != "fill" || inp["input_type"] != "text" {
			t.Fatalf("unexpected input fields: %#v", inp)
		}
		inpVal := inp["behaviors"].([]any)[0].(map[string]any)["value"].(map[string]any)
		if inpVal["action"] != "inline_reply" || inpVal["entry_id"] != entry.ID {
			t.Fatalf("input callback value = %#v", inpVal)
		}

		// Ordering: last pick_opt < delegate < inline_reply input < open_url button.
		lastPickIdx, delIdx, inpIdx, openIdx := -1, -1, -1, -1
		for i, el := range doc.Body.Elements {
			switch el["tag"] {
			case "button":
				behaviors, _ := el["behaviors"].([]any)
				if len(behaviors) == 0 {
					continue
				}
				bm, _ := behaviors[0].(map[string]any)
				switch bm["type"] {
				case "callback":
					val, _ := bm["value"].(map[string]any)
					if val["action"] == "pick_opt" {
						lastPickIdx = i
					} else if val["action"] == "delegate" {
						delIdx = i
					}
				case "open_url":
					openIdx = i
				}
			case "input":
				inpIdx = i
			}
		}
		if !(lastPickIdx >= 0 && lastPickIdx < delIdx && delIdx < inpIdx && inpIdx < openIdx) {
			t.Fatalf("unexpected element order: lastPick=%d delegate=%d input=%d open=%d", lastPickIdx, delIdx, inpIdx, openIdx)
		}

		// Custom label is reused and sanitized.
		_, customDoc := decodeFeishuCardForTest(t, buildFeishuEntryCardWithOptions(entry, "", "", feishuEntryCardOptions{
			delegateEnabled: true,
			delegateLabel:   "  交给边牧\t拍板  ",
		}))
		customDel := extractButtonsByAction(customDoc.Body.Elements, "delegate")
		if len(customDel) != 1 {
			t.Fatalf("custom delegate button missing")
		}
		if got := customDel[0]["text"].(map[string]any)["content"].(string); got != "交给边牧 拍板" {
			t.Fatalf("custom delegate label = %q, want %q", got, "交给边牧 拍板")
		}

		// Disabled toggle hides delegate button while keeping inline reply input.
		_, offDoc := decodeFeishuCardForTest(t, buildFeishuEntryCardWithOptions(entry, "", "", feishuEntryCardOptions{
			delegateEnabled: false,
		}))
		if len(extractButtonsByAction(offDoc.Body.Elements, "delegate")) != 0 {
			t.Fatalf("disabled DelegateDecisionEnabled must omit delegate button")
		}
		if len(extractInlineReplyInputs(offDoc.Body.Elements)) != 1 {
			t.Fatalf("disabled DelegateDecisionEnabled must still keep inline_reply input")
		}

		// Resolved card strips options, delegate button, and inline reply input.
		_, resDoc := decodeFeishuCardForTest(t, buildFeishuEntryCardWithOptions(entry, "http://127.0.0.1:7788/#/calico", "已选择：就决定交给你了", feishuEntryCardOptions{
			delegateEnabled: true,
		}))
		if len(extractButtonsByAction(resDoc.Body.Elements, "pick_opt")) != 0 ||
			len(extractButtonsByAction(resDoc.Body.Elements, "delegate")) != 0 ||
			len(extractInlineReplyInputs(resDoc.Body.Elements)) != 0 {
			t.Fatalf("resolved card must strip all interactive decision elements: %#v", resDoc.Body.Elements)
		}
	})

	t.Run("delegate exemptions and inline reply eligibility matrix", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name         string
			entry        Entry
			cardOpts     feishuEntryCardOptions
			wantDelegate bool
			wantInput    bool
		}{
			{
				name:         "single option hides delegate but keeps inline reply",
				entry:        Entry{ID: "e_single", Role: "calico", Text: "确认继续吗？", Options: []string{"继续"}},
				cardOpts:     feishuEntryCardOptions{delegateEnabled: true},
				wantDelegate: false,
				wantInput:    true,
			},
			{
				name:         "check card hides delegate but keeps inline reply",
				entry:        Entry{ID: "e_check", Role: "calico", Text: "请核对变更单", Check: true},
				cardOpts:     feishuEntryCardOptions{delegateEnabled: true},
				wantDelegate: false,
				wantInput:    true,
			},
			{
				name: "quota switch via SwitchOptions hides both delegate and inline reply",
				entry: Entry{
					ID:            "e_sw1",
					Role:          "calico",
					Text:          "当前模型配额已用尽",
					Options:       []string{"切到引擎 A", "切到引擎 B"},
					SwitchOptions: []RouterSwitchOption{{Label: "切到引擎 A", Kind: "codex"}, {Label: "切到引擎 B", Kind: "claude"}},
				},
				cardOpts:     feishuEntryCardOptions{delegateEnabled: true},
				wantDelegate: false,
				wantInput:    false,
			},
			{
				name: "quota switch via tone hides both delegate and inline reply",
				entry: Entry{
					ID:      "e_sw2",
					Role:    "calico",
					Tone:    "quota-switch",
					Text:    "配额不足",
					Options: []string{"切 A", "切 B"},
				},
				cardOpts:     feishuEntryCardOptions{delegateEnabled: true},
				wantDelegate: false,
				wantInput:    false,
			},
			{
				name: "external approval_action hides delegate but allows inline reply",
				entry: Entry{
					ID:             "e_apv1",
					Role:           "calico",
					Text:           "外发评论草稿待确认",
					Options:        []string{"确认发送", "先不发"},
					ApprovalAction: "forge_comment",
				},
				cardOpts:     feishuEntryCardOptions{delegateEnabled: true},
				wantDelegate: false,
				wantInput:    true,
			},
			{
				name: "externalApproval flag (quoted approval context) hides delegate but allows inline reply",
				entry: Entry{
					ID:      "e_apv2",
					Role:    "calico",
					Text:    "修改后的外发草稿",
					Options: []string{"发这版", "取消"},
				},
				cardOpts:     feishuEntryCardOptions{delegateEnabled: true, externalApproval: true},
				wantDelegate: false,
				wantInput:    true,
			},
			{
				name: "peer-note hides delegate",
				entry: Entry{
					ID:      "e_pn",
					Role:    "calico",
					Tone:    "peer-note",
					Text:    "好友便签",
					Options: []string{"记下", "忽略"},
				},
				cardOpts:     feishuEntryCardOptions{delegateEnabled: true},
				wantDelegate: false,
				wantInput:    true,
			},
			{
				name: "options already containing built-in zh delegate label skip duplicate delegate button",
				entry: Entry{
					ID:      "e_dup_zh",
					Role:    "calico",
					Text:    "怎么推进？",
					Options: []string{"方案 A", "就决定交给你了"},
				},
				cardOpts:     feishuEntryCardOptions{delegateEnabled: true},
				wantDelegate: false,
				wantInput:    true,
			},
			{
				name: "options already containing built-in en delegate label skip duplicate delegate button",
				entry: Entry{
					ID:      "e_dup_en",
					Role:    "calico",
					Text:    "Which plan?",
					Options: []string{"Plan A", "Your call"},
				},
				cardOpts:     feishuEntryCardOptions{delegateEnabled: true},
				wantDelegate: false,
				wantInput:    true,
			},
			{
				name: "options matching custom delegate label skip duplicate delegate button",
				entry: Entry{
					ID:      "e_dup_custom",
					Role:    "calico",
					Text:    "选哪个？",
					Options: []string{"方案 A", "**从第一性原理出发！**"},
				},
				cardOpts:     feishuEntryCardOptions{delegateEnabled: true, delegateLabel: "从第一性原理出发"},
				wantDelegate: false,
				wantInput:    true,
			},
			{
				name: "regression long multi-step action option mentioning 你拍板 keeps delegate button",
				entry: Entry{
					ID:      "e_long_plan",
					Role:    "calico",
					Text:    "下一步按哪种方式推进？",
					Options: []string{"查清缺口先汇报，你拍板再补抽重跑（推荐）", "直接全量重跑"},
				},
				cardOpts:     feishuEntryCardOptions{delegateEnabled: true},
				wantDelegate: true,
				wantInput:    true,
			},
			{
				name: "plain info broadcast without options or check omits both delegate and input",
				entry: Entry{
					ID:   "e_info",
					Role: "calico",
					Tone: "info",
					Text: "单测已跑绿",
				},
				cardOpts:     feishuEntryCardOptions{delegateEnabled: true},
				wantDelegate: false,
				wantInput:    false,
			},
		}

		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				_, doc := decodeFeishuCardForTest(t, buildFeishuEntryCardWithOptions(&tc.entry, "http://127.0.0.1:7788/#/calico", "", tc.cardOpts))
				gotDel := len(extractButtonsByAction(doc.Body.Elements, "delegate")) > 0
				gotInp := len(extractInlineReplyInputs(doc.Body.Elements)) > 0
				if gotDel != tc.wantDelegate {
					t.Fatalf("delegate rendered = %v, want %v", gotDel, tc.wantDelegate)
				}
				if gotInp != tc.wantInput {
					t.Fatalf("inline_reply rendered = %v, want %v", gotInp, tc.wantInput)
				}
			})
		}
	})
}

func TestFeishuCardDelegateCallbackAndSecurityGuardrails(t *testing.T) {
	t.Parallel()
	_, sp, fa, _, sink := setupFeishuTestHarness(t)
	ctx := context.Background()

	makeDelegateEv := func(eventID, entryID string) *larkcallback.CardActionTriggerEvent {
		return &larkcallback.CardActionTriggerEvent{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: eventID}},
			Event: &larkcallback.CardActionTriggerRequest{
				Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
				Context:  &larkcallback.Context{OpenChatID: "oc_p2p_owner", OpenMessageID: "om_card_" + entryID},
				Action:   &larkcallback.CallBackAction{Tag: "button", Value: map[string]any{"action": "delegate", "entry_id": entryID}},
			},
		}
	}

	// 1) Normal 2-opt card: default label delegate commits Pick, clears pending, wakes Router, updates card, and blocks duplicates.
	normalEntry, _ := sp.Reply(mainThread, "按钮排版选哪种？", "", []string{"紧凑列表", "双栏卡片"}, false)
	_ = saveIntegrationMessage(sp.db, IntegrationMessage{
		EntryID: normalEntry.ID, Kind: feishuKind, ChatID: "oc_p2p_owner", ExternalID: "om_card_" + normalEntry.ID,
	})

	resp, err := fa.handleCardAction(ctx, makeDelegateEv("evt_del_ok_1", normalEntry.ID), sink)
	if err != nil {
		t.Fatalf("delegate callback err: %v", err)
	}
	if resp == nil || resp.Toast == nil || resp.Toast.Type != "success" || resp.Card == nil {
		t.Fatalf("unexpected delegate response: %+v", resp)
	}
	rawCard, docCard := decodeFeishuCardForTest(t, resp.Card.Data.(map[string]any))
	if !strings.Contains(rawCard, "已选择："+defaultDelegateDecisionLabelZH) {
		t.Fatalf("resolved card missing delegate summary:\n%s", rawCard)
	}
	if len(extractButtonsByAction(docCard.Body.Elements, "pick_opt")) != 0 ||
		len(extractButtonsByAction(docCard.Body.Elements, "delegate")) != 0 ||
		len(extractInlineReplyInputs(docCard.Body.Elements)) != 0 {
		t.Fatalf("resolved delegate card must strip pending controls:\n%s", rawCard)
	}

	sp.mu.Lock()
	cur := sp.findEntryLocked(normalEntry.ID)
	trigCountAfter1 := len(sp.st.Triggers)
	lastTrig := sp.st.Triggers[trigCountAfter1-1]
	pend := sp.pendingLocked(sp.now())
	sp.mu.Unlock()
	if cur == nil || cur.Pick == nil || cur.Pick.State != "picked" || cur.Pick.Text != defaultDelegateDecisionLabelZH {
		t.Fatalf("entry pick after delegate = %+v", cur)
	}
	if !lastTrig.Immediate || lastTrig.ApprovalToken != "" || !strings.Contains(lastTrig.Text, defaultDelegateDecisionLabelZH) {
		t.Fatalf("unexpected delegate trigger: %+v", lastTrig)
	}
	for _, p := range pend {
		if p.ID == normalEntry.ID {
			t.Fatalf("entry %s must be removed from pending after delegate", normalEntry.ID)
		}
	}

	// Duplicate click is strictly idempotent.
	dupResp, err := fa.handleCardAction(ctx, makeDelegateEv("evt_del_dup_1", normalEntry.ID), sink)
	if err != nil {
		t.Fatalf("duplicate delegate err: %v", err)
	}
	if dupResp == nil || dupResp.Toast == nil || dupResp.Toast.Type != "info" || !strings.Contains(dupResp.Toast.Content, "已经处理过了") {
		t.Fatalf("unexpected duplicate delegate response: %+v", dupResp)
	}
	sp.mu.Lock()
	if len(sp.st.Triggers) != trigCountAfter1 {
		sp.mu.Unlock()
		t.Fatalf("duplicate delegate click created extra trigger: got %d want %d", len(sp.st.Triggers), trigCountAfter1)
	}
	sp.mu.Unlock()

	// 2) Custom DelegateDecisionLabel is honored by both card options and callback.
	sp.mu.Lock()
	sp.st.Settings.DelegateDecisionLabel = newString("交给边牧拍板")
	sp.mu.Unlock()
	customEntry, _ := sp.Reply(mainThread, "日志格式选哪种？", "", []string{"JSON", "文本"}, false)
	cardOpts := fa.entryCardOptions(customEntry, "ou_allowed_owner")
	if !cardOpts.delegateEnabled || cardOpts.delegateLabel != "交给边牧拍板" {
		t.Fatalf("entryCardOptions mismatch: %+v", cardOpts)
	}
	respCustom, err := fa.handleCardAction(ctx, makeDelegateEv("evt_del_custom_1", customEntry.ID), sink)
	if err != nil || respCustom == nil || respCustom.Toast == nil || respCustom.Toast.Type != "success" {
		t.Fatalf("custom delegate callback failed: resp=%+v err=%v", respCustom, err)
	}
	sp.mu.Lock()
	customCur := sp.findEntryLocked(customEntry.ID)
	sp.mu.Unlock()
	if customCur == nil || customCur.Pick == nil || customCur.Pick.Text != "交给边牧拍板" {
		t.Fatalf("custom delegate pick = %+v, want 交给边牧拍板", customCur)
	}
	sp.mu.Lock()
	sp.st.Settings.DelegateDecisionLabel = newString("")
	sp.mu.Unlock()

	// 3) Security redlines: forged delegate callback on external approval card MUST be rejected
	//    without resolving the card, without activating approval token, and real pick_opt still works afterwards.
	apvOpts := []string{"确认发送", "先不发"}
	apvScope, err := normalizeApprovalScope(approvalActionForgeComment, "mockforge:org/repo#99", "", []string{"1"}, apvOpts)
	if err != nil {
		t.Fatalf("normalizeApprovalScope: %v", err)
	}
	apvEntry, _, err := sp.postReplyWithGrounding(mainThread, "准备外发评论到 PR #99", "", "", apvOpts, false, nil, SourceMeta{}, false, "", nil, apvScope)
	if err != nil {
		t.Fatalf("postReplyWithGrounding approval: %v", err)
	}
	_ = saveIntegrationMessage(sp.db, IntegrationMessage{
		EntryID: apvEntry.ID, Kind: feishuKind, ChatID: "oc_p2p_owner", ExternalID: "om_card_" + apvEntry.ID,
	})
	if opts := fa.entryCardOptions(apvEntry, "ou_allowed_owner"); !opts.externalApproval {
		t.Fatalf("entryCardOptions must detect externalApproval on approval-scoped entry")
	}

	sp.mu.Lock()
	trigBeforeRedlines := len(sp.st.Triggers)
	sp.mu.Unlock()

	apvDelResp, err := fa.handleCardAction(ctx, makeDelegateEv("evt_del_apv_forged", apvEntry.ID), sink)
	if err != nil {
		t.Fatalf("forged approval delegate err: %v", err)
	}
	if apvDelResp == nil || apvDelResp.Toast == nil || apvDelResp.Toast.Type != "warning" || apvDelResp.Card != nil {
		t.Fatalf("forged approval delegate must return warning toast without replacing card: %+v", apvDelResp)
	}
	if rec, _ := getIntegrationMessage(sp.db, apvEntry.ID, feishuKind); rec == nil || rec.Resolved {
		t.Fatalf("rejected approval delegate must NOT mark card resolved: %+v", rec)
	}
	if apvRec, ok := sp.approvalStatusForEntry(apvEntry.ID); !ok || apvRec.Status != approvalStatusPending {
		t.Fatalf("rejected approval delegate altered approval token status: ok=%v rec=%+v", ok, apvRec)
	}
	sp.mu.Lock()
	if len(sp.st.Triggers) != trigBeforeRedlines {
		sp.mu.Unlock()
		t.Fatalf("rejected approval delegate emitted unexpected trigger")
	}
	sp.mu.Unlock()

	// Quoted follow-up card referencing apvEntry is also blocked from delegation.
	quotedApv, _ := sp.Reply(mainThread, "按修改意见更新后的外发草稿", apvEntry.ID, []string{"发这版", "算了"}, false)
	if opts := fa.entryCardOptions(quotedApv, "ou_allowed_owner"); !opts.externalApproval {
		t.Fatalf("entryCardOptions must detect externalApproval via quoted approval card")
	}
	qResp, err := fa.handleCardAction(ctx, makeDelegateEv("evt_del_quoted_apv", quotedApv.ID), sink)
	if err != nil || qResp == nil || qResp.Toast == nil || qResp.Toast.Type != "warning" || qResp.Card != nil {
		t.Fatalf("forged delegate on quoted approval card must be rejected: resp=%+v err=%v", qResp, err)
	}

	// Legitimate explicit pick_opt on apvEntry STILL works and activates the approval token!
	realPickResp, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_apv_real_pick"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
			Context:  &larkcallback.Context{OpenChatID: "oc_p2p_owner", OpenMessageID: "om_card_" + apvEntry.ID},
			Action:   &larkcallback.CallBackAction{Tag: "button", Value: map[string]any{"action": "pick_opt", "entry_id": apvEntry.ID, "opt_idx": "0"}},
		},
	}, sink)
	if err != nil || realPickResp == nil || realPickResp.Toast == nil || realPickResp.Toast.Type != "success" {
		t.Fatalf("real pick_opt after rejected delegate failed: resp=%+v err=%v", realPickResp, err)
	}
	if apvRec, ok := sp.approvalStatusForEntry(apvEntry.ID); !ok || apvRec.Status != approvalStatusActive {
		t.Fatalf("real pick_opt should activate approval token: ok=%v rec=%+v", ok, apvRec)
	}

	// 4) Single-option, --check, quota-switch, already-has-delegate-opt, and disabled-pref forged delegate callbacks are all rejected.
	singleEntry, _ := sp.Reply(mainThread, "确认继续吗？", "", []string{"继续"}, false)
	checkEntry, _ := sp.Reply(mainThread, "请手动检查发布日志", "", nil, true)
	switchEntry, _ := sp.Reply(mainThread, "额度用尽，选引擎", "", []string{"切 A", "切 B"}, false)
	sp.mu.Lock()
	if se := sp.findEntryLocked(switchEntry.ID); se != nil {
		se.Tone = "quota-switch"
		se.SwitchOptions = []RouterSwitchOption{{Label: "切 A", Kind: "codex"}, {Label: "切 B", Kind: "claude"}}
	}
	sp.mu.Unlock()
	dupOptEntry, _ := sp.Reply(mainThread, "选方案", "", []string{"方案 A", defaultDelegateDecisionLabelZH}, false)

	for _, id := range []string{singleEntry.ID, checkEntry.ID, switchEntry.ID, dupOptEntry.ID} {
		_ = saveIntegrationMessage(sp.db, IntegrationMessage{
			EntryID: id, Kind: feishuKind, ChatID: "oc_p2p_owner", ExternalID: "om_card_" + id,
		})
		r, err := fa.handleCardAction(ctx, makeDelegateEv("evt_del_rej_"+id, id), sink)
		if err != nil || r == nil || r.Toast == nil || r.Toast.Type != "warning" || r.Card != nil {
			t.Fatalf("forged delegate on %s should reject with warning & nil card, got resp=%+v err=%v", id, r, err)
		}
		if rec, _ := getIntegrationMessage(sp.db, id, feishuKind); rec == nil || rec.Resolved {
			t.Fatalf("rejected delegate on %s must keep card unresolved: %+v", id, rec)
		}
	}

	// Disabled DelegateDecisionEnabled rejects forged delegate callback without resolving.
	offEntry, _ := sp.Reply(mainThread, "配色二选一", "", []string{"暖白", "深灰"}, false)
	_ = saveIntegrationMessage(sp.db, IntegrationMessage{
		EntryID: offEntry.ID, Kind: feishuKind, ChatID: "oc_p2p_owner", ExternalID: "om_card_" + offEntry.ID,
	})
	sp.mu.Lock()
	sp.st.Settings.DelegateDecisionEnabled = newBool(false)
	sp.mu.Unlock()
	offResp, err := fa.handleCardAction(ctx, makeDelegateEv("evt_del_off", offEntry.ID), sink)
	if err != nil || offResp == nil || offResp.Toast == nil || offResp.Toast.Type != "warning" || offResp.Card != nil {
		t.Fatalf("disabled delegate must reject with warning & nil card: resp=%+v err=%v", offResp, err)
	}
	if rec, _ := getIntegrationMessage(sp.db, offEntry.ID, feishuKind); rec == nil || rec.Resolved {
		t.Fatalf("disabled delegate must keep card unresolved: %+v", rec)
	}
}

func TestFeishuCardInlineReplyCallbackEndToEnd(t *testing.T) {
	t.Parallel()
	_, sp, fa, _, sink := setupFeishuTestHarness(t)
	ctx := context.Background()

	// 1) --opt card with standalone input_value: empty whitespace toast first, then valid submission, then duplicate idempotency.
	optEntry, _ := sp.Reply(mainThread, "灰度发布策略选哪一种？", "", []string{"10% 灰度", "全量发布"}, false)
	_ = saveIntegrationMessage(sp.db, IntegrationMessage{
		EntryID: optEntry.ID, Kind: feishuKind, ChatID: "oc_p2p_owner", ExternalID: "om_card_" + optEntry.ID,
	})

	sp.mu.Lock()
	entriesBefore := len(sp.st.Entries)
	trigsBefore := len(sp.st.Triggers)
	sp.mu.Unlock()

	emptyResp, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_inline_empty_1"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
			Context:  &larkcallback.Context{OpenChatID: "oc_p2p_owner", OpenMessageID: "om_card_" + optEntry.ID},
			Action: &larkcallback.CallBackAction{
				Tag:        "input",
				Name:       feishuInlineReplyInputName,
				InputValue: "   \t\n  ",
				Value:      map[string]any{"action": "inline_reply", "entry_id": optEntry.ID},
			},
		},
	}, sink)
	if err != nil {
		t.Fatalf("empty inline_reply err: %v", err)
	}
	if emptyResp == nil || emptyResp.Toast == nil || emptyResp.Toast.Type != "warning" || emptyResp.Card != nil {
		t.Fatalf("empty inline_reply must return friendly warning toast without replacing card: %+v", emptyResp)
	}
	if rec, _ := getIntegrationMessage(sp.db, optEntry.ID, feishuKind); rec == nil || rec.Resolved {
		t.Fatalf("empty inline_reply must NOT resolve card: %+v", rec)
	}
	sp.mu.Lock()
	if len(sp.st.Entries) != entriesBefore || len(sp.st.Triggers) != trigsBefore {
		sp.mu.Unlock()
		t.Fatalf("empty inline_reply must NOT persist entry or trigger")
	}
	sp.mu.Unlock()

	// Now submit a real supplemented reply with leading/trailing whitespace.
	replyResp, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_inline_ok_1"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
			Context:  &larkcallback.Context{OpenChatID: "oc_p2p_owner", OpenMessageID: "om_card_" + optEntry.ID},
			Action: &larkcallback.CallBackAction{
				Tag:        "input",
				Name:       feishuInlineReplyInputName,
				InputValue: "  先切 5% 观察半小时，没报错再扩到 20%  ",
				Value:      map[string]any{"action": "inline_reply", "entry_id": optEntry.ID},
			},
		},
	}, sink)
	if err != nil {
		t.Fatalf("valid inline_reply err: %v", err)
	}
	if replyResp == nil || replyResp.Toast == nil || replyResp.Toast.Type != "success" || replyResp.Card == nil {
		t.Fatalf("unexpected inline_reply response: %+v", replyResp)
	}
	wantText := "先切 5% 观察半小时，没报错再扩到 20%"
	rawReplyCard, docReplyCard := decodeFeishuCardForTest(t, replyResp.Card.Data.(map[string]any))
	if !strings.Contains(rawReplyCard, "已补充："+wantText) {
		t.Fatalf("updated card missing supplemented reply text:\n%s", rawReplyCard)
	}
	if len(extractButtonsByAction(docReplyCard.Body.Elements, "pick_opt")) != 0 ||
		len(extractButtonsByAction(docReplyCard.Body.Elements, "delegate")) != 0 ||
		len(extractInlineReplyInputs(docReplyCard.Body.Elements)) != 0 {
		t.Fatalf("updated inline_reply card must remove all pending buttons and input:\n%s", rawReplyCard)
	}

	sp.mu.Lock()
	optCur := sp.findEntryLocked(optEntry.ID)
	lastUser := sp.st.Entries[len(sp.st.Entries)-1]
	lastTrig := sp.st.Triggers[len(sp.st.Triggers)-1]
	trigsAfterReply := len(sp.st.Triggers)
	entriesAfterReply := len(sp.st.Entries)
	pend := sp.pendingLocked(sp.now())
	sp.mu.Unlock()
	if optCur == nil || optCur.Pick == nil || optCur.Pick.State != "custom" || optCur.Pick.Text != wantText {
		t.Fatalf("opt entry pick = %+v, want custom %q", optCur, wantText)
	}
	if lastUser.Role != "user" || lastUser.Text != wantText || lastUser.Re == nil || lastUser.Re.Entry != optEntry.ID || lastUser.Channel != feishuKind {
		t.Fatalf("unexpected created user entry: %+v", lastUser)
	}
	if !lastTrig.Immediate || lastTrig.From != "feishu" || !strings.Contains(lastTrig.Text, wantText) {
		t.Fatalf("unexpected inline_reply trigger: %+v", lastTrig)
	}
	for _, p := range pend {
		if p.ID == optEntry.ID {
			t.Fatalf("opt entry %s must be cleared from pending after inline_reply", optEntry.ID)
		}
	}

	// Duplicate inline_reply and subsequent pick_opt are strictly idempotent.
	dupResp, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_inline_dup_1"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
			Context:  &larkcallback.Context{OpenChatID: "oc_p2p_owner", OpenMessageID: "om_card_" + optEntry.ID},
			Action: &larkcallback.CallBackAction{
				Tag:        "input",
				InputValue: "重复提交的内容",
				Value:      map[string]any{"action": "inline_reply", "entry_id": optEntry.ID},
			},
		},
	}, sink)
	if err != nil || dupResp == nil || dupResp.Toast == nil || dupResp.Toast.Type != "info" || dupResp.Card == nil {
		t.Fatalf("duplicate inline_reply response = %+v err=%v", dupResp, err)
	}
	dupRaw, _ := decodeFeishuCardForTest(t, dupResp.Card.Data.(map[string]any))
	if !strings.Contains(dupRaw, "已补充："+wantText) {
		t.Fatalf("duplicate resolved card should preserve original custom reply:\n%s", dupRaw)
	}
	sp.mu.Lock()
	if len(sp.st.Triggers) != trigsAfterReply || len(sp.st.Entries) != entriesAfterReply {
		sp.mu.Unlock()
		t.Fatalf("duplicate inline_reply mutated entries/triggers")
	}
	sp.mu.Unlock()

	// 2) --check card via FormValue also settles cleanly and delivers formal human reply.
	checkEntry, _ := sp.Reply(mainThread, "请确认上线清单是否完整", "", nil, true)
	_ = saveIntegrationMessage(sp.db, IntegrationMessage{
		EntryID: checkEntry.ID, Kind: feishuKind, ChatID: "oc_p2p_owner", ExternalID: "om_card_" + checkEntry.ID,
	})
	checkResp, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_inline_check_1"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
			Context:  &larkcallback.Context{OpenChatID: "oc_p2p_owner", OpenMessageID: "om_card_" + checkEntry.ID},
			Action: &larkcallback.CallBackAction{
				Tag:       "button",
				FormValue: map[string]any{feishuInlineReplyInputName: "  已核对，顺便补上回滚脚本链接  "},
				Value:     map[string]any{"action": "inline_reply", "entry_id": checkEntry.ID},
			},
		},
	}, sink)
	if err != nil || checkResp == nil || checkResp.Toast == nil || checkResp.Toast.Type != "success" || checkResp.Card == nil {
		t.Fatalf("check card inline_reply failed: resp=%+v err=%v", checkResp, err)
	}
	checkRaw, checkDoc := decodeFeishuCardForTest(t, checkResp.Card.Data.(map[string]any))
	if !strings.Contains(checkRaw, "已补充：已核对，顺便补上回滚脚本链接") {
		t.Fatalf("check card missing supplemented text:\n%s", checkRaw)
	}
	if len(extractButtonsByAction(checkDoc.Body.Elements, "ack")) != 0 || len(extractInlineReplyInputs(checkDoc.Body.Elements)) != 0 {
		t.Fatalf("resolved check card must remove ack button and input:\n%s", checkRaw)
	}
	sp.mu.Lock()
	checkCur := sp.findEntryLocked(checkEntry.ID)
	checkDismissed := sp.st.Dismissed[checkEntry.ID]
	sp.mu.Unlock()
	if !checkDismissed || checkCur == nil || checkCur.Pick == nil || checkCur.Pick.State != "custom" || checkCur.Pick.Text != "已核对，顺便补上回滚脚本链接" {
		t.Fatalf("check entry state mismatch: dismissed=%v entry=%+v", checkDismissed, checkCur)
	}

	// 3) Approval-scoped card supports inline_reply without activating external approval token.
	apvInlineOpts := []string{"确认发送", "取消"}
	apvInlineScope, err := normalizeApprovalScope(approvalActionFeishuReply, "oc_grp_1:om_1", "", []string{"1"}, apvInlineOpts)
	if err != nil {
		t.Fatalf("normalizeApprovalScope inline: %v", err)
	}
	apvEntry, _, err := sp.postReplyWithGrounding(mainThread, "拟外发群公告草稿", "", "", apvInlineOpts, false, nil, SourceMeta{}, false, "", nil, apvInlineScope)
	if err != nil {
		t.Fatalf("postReplyWithGrounding inline approval: %v", err)
	}
	apvInlineResp, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_inline_apv_1"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
			Context:  &larkcallback.Context{OpenChatID: "oc_p2p_owner", OpenMessageID: "om_card_" + apvEntry.ID},
			Action: &larkcallback.CallBackAction{
				Tag:        "input",
				InputValue: "把第二句语气改温和一点再给我看",
				Value:      map[string]any{"action": "inline_reply", "entry_id": apvEntry.ID},
			},
		},
	}, sink)
	if err != nil || apvInlineResp == nil || apvInlineResp.Toast == nil || apvInlineResp.Toast.Type != "success" {
		t.Fatalf("approval card inline_reply failed: resp=%+v err=%v", apvInlineResp, err)
	}
	if apvRec, ok := sp.approvalStatusForEntry(apvEntry.ID); ok && apvRec.Status == approvalStatusActive {
		t.Fatalf("inline_reply on approval card must NEVER activate external approval token: %+v", apvRec)
	}

	// 4) Quota-switch and plain non-pending cards reject inline_reply without resolving.
	switchEntry, _ := sp.Reply(mainThread, "额度耗尽", "", []string{"切 A", "切 B"}, false)
	sp.mu.Lock()
	if se := sp.findEntryLocked(switchEntry.ID); se != nil {
		se.Tone = "quota-switch"
		se.SwitchOptions = []RouterSwitchOption{{Label: "切 A", Kind: "codex"}}
	}
	sp.mu.Unlock()
	infoEntry, _ := sp.Reply(mainThread, "进度汇报：已完成", "", nil, false)
	for _, id := range []string{switchEntry.ID, infoEntry.ID} {
		_ = saveIntegrationMessage(sp.db, IntegrationMessage{
			EntryID: id, Kind: feishuKind, ChatID: "oc_p2p_owner", ExternalID: "om_card_" + id,
		})
		r, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
			EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_inline_rej_" + id}},
			Event: &larkcallback.CardActionTriggerRequest{
				Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
				Context:  &larkcallback.Context{OpenChatID: "oc_p2p_owner", OpenMessageID: "om_card_" + id},
				Action: &larkcallback.CallBackAction{
					Tag:        "input",
					InputValue: "补充说明",
					Value:      map[string]any{"action": "inline_reply", "entry_id": id},
				},
			},
		}, sink)
		if err != nil || r == nil || r.Toast == nil || r.Toast.Type != "warning" || r.Card != nil {
			t.Fatalf("inline_reply on %s should reject with warning & nil card: resp=%+v err=%v", id, r, err)
		}
		if rec, _ := getIntegrationMessage(sp.db, id, feishuKind); rec == nil || rec.Resolved {
			t.Fatalf("rejected inline_reply on %s must keep card unresolved: %+v", id, rec)
		}
	}
}
