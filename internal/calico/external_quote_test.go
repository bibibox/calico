package calico

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"unicode/utf8"
)

func TestCleanExternalQuote(t *testing.T) {
	t.Parallel()

	if got := cleanExternalQuote(nil); got != nil {
		t.Fatalf("nil input = %+v, want nil", got)
	}
	if got := cleanExternalQuote(&ExternalQuoteInput{Who: "Alice", Text: "  \r\n\t \x00\x07\x1b "}); got != nil {
		t.Fatalf("whitespace/control-only text = %+v, want nil", got)
	}

	got := cleanExternalQuote(&ExternalQuoteInput{
		Who:  "  Alice\r\n  Chen\x00 ",
		Text: "  第一行\r\n\t第二行\x00\x07\r第三行  ",
	})
	if got == nil {
		t.Fatal("expected cleaned quote, got nil")
	}
	if got.Entry != "" || got.Worker != "" || got.Excerpt {
		t.Fatalf("external quote must keep Entry/Worker empty and Excerpt=false: %+v", got)
	}
	if got.Who != "Alice Chen" {
		t.Fatalf("Who = %q, want %q", got.Who, "Alice Chen")
	}
	wantText := "第一行\n\t第二行\n第三行"
	if got.Text != wantText {
		t.Fatalf("Text = %q, want %q", got.Text, wantText)
	}

	// Empty author is allowed when quoted text is non-empty.
	noWho := cleanExternalQuote(&ExternalQuoteInput{Text: "plain quoted note"})
	if noWho == nil || noWho.Who != "" || noWho.Text != "plain quoted note" {
		t.Fatalf("noWho = %+v, want Who=\"\" Text=%q", noWho, "plain quoted note")
	}

	// Author cap at externalQuoteWhoMaxRunes.
	longWho := strings.Repeat("名", externalQuoteWhoMaxRunes+15)
	gotLongWho := cleanExternalQuote(&ExternalQuoteInput{Who: longWho, Text: "ok"})
	if gotLongWho == nil || utf8.RuneCountInString(gotLongWho.Who) != externalQuoteWhoMaxRunes || !strings.HasSuffix(gotLongWho.Who, "…") {
		t.Fatalf("longWho = %+v (runes=%d), want %d runes with ellipsis", gotLongWho, utf8.RuneCountInString(gotLongWho.Who), externalQuoteWhoMaxRunes)
	}

	// Exact externalQuoteMaxRunes (4000) preserved verbatim.
	exact4000 := strings.Repeat("引", externalQuoteMaxRunes)
	gotExact := cleanExternalQuote(&ExternalQuoteInput{Who: "Bob", Text: exact4000})
	if gotExact == nil || gotExact.Text != exact4000 || utf8.RuneCountInString(gotExact.Text) != externalQuoteMaxRunes {
		t.Fatalf("exact 4000 runes altered: got runes=%d", utf8.RuneCountInString(gotExact.Text))
	}

	// Over externalQuoteMaxRunes truncated cleanly on rune boundary with ellipsis and valid UTF-8.
	over := strings.Repeat("测🚀", externalQuoteMaxRunes/2+80)
	gotOver := cleanExternalQuote(&ExternalQuoteInput{Who: "Bob", Text: over})
	if gotOver == nil {
		t.Fatal("expected truncated quote, got nil")
	}
	if !utf8.ValidString(gotOver.Text) {
		t.Fatal("truncated external quote produced invalid UTF-8")
	}
	if n := utf8.RuneCountInString(gotOver.Text); n != externalQuoteMaxRunes {
		t.Fatalf("truncated rune count = %d, want %d", n, externalQuoteMaxRunes)
	}
	if !strings.HasSuffix(gotOver.Text, "…") {
		t.Fatalf("truncated external quote missing ellipsis suffix")
	}

	// Internal excerpt and reply-to clip caps remain unaffected.
	if quoteExcerptMaxRunes != 300 || replyToQuoteClipRunes != 800 {
		t.Fatalf("internal quote caps changed unexpectedly: excerpt=%d replyTo=%d", quoteExcerptMaxRunes, replyToQuoteClipRunes)
	}
}

func TestSuperSayExternalQuoteAndRouterDelivery(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st, err := loadState(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{token: "test-tok", home: dir, web: fstest.MapFS{}}
	sp := &Super{s: srv, db: db, dir: dir, st: st, subs: map[chan struct{}]bool{}}
	srv.sup = sp
	mux := http.NewServeMux()
	srv.superRoutes(mux)
	mux.Handle("GET /api/version", srv.auth(http.HandlerFunc(srv.getVersion)))

	doReq := func(method, path string, body any) (int, map[string]any) {
		var rBody *bytes.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rBody = bytes.NewReader(b)
		} else {
			rBody = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rBody)
		req.Header.Set("Authorization", "Bearer test-tok")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// 1) GET /api/version advertises external_quote capability for bridge probing.
	verCode, verOut := doReq(http.MethodGet, "/api/version", nil)
	if verCode != http.StatusOK {
		t.Fatalf("GET /api/version = %d, want 200", verCode)
	}
	rawCaps, _ := verOut["capabilities"].([]any)
	caps := make([]string, 0, len(rawCaps))
	for _, c := range rawCaps {
		if s, ok := c.(string); ok {
			caps = append(caps, s)
		}
	}
	if !slices.Contains(caps, "external_quote") {
		t.Fatalf("GET /api/version capabilities = %v, want external_quote", caps)
	}

	// 2) Long multi-line external quote (> defaultDeliverSpillRunes = 2000, <= 4000)
	//    persists cleanly in Entry.Re and delivers intact to Router without spilling the user instruction.
	longQuoteBody := "线上告警摘要：\n" + strings.Repeat("第N行详细排查记录包含错误码502与上游节点耗时统计。\n", 110) + "尾行结论：建议先切备用集群。"
	if n := utf8.RuneCountInString(longQuoteBody); n <= defaultDeliverSpillRunes || n > externalQuoteMaxRunes {
		t.Fatalf("test fixture rune count = %d, want in (%d, %d]", n, defaultDeliverSpillRunes, externalQuoteMaxRunes)
	}
	code, r1 := doReq(http.MethodPost, "/api/super/say", map[string]any{
		"text":          "帮我按这个告警排查根因并给修复建议",
		"source_label":  "Bridge · #ops",
		"client_msg_id": "ext-q-1",
		"quote": map[string]any{
			"who":  "Alice",
			"text": longQuoteBody,
		},
	})
	if code != http.StatusOK {
		t.Fatalf("POST /api/super/say with quote: status=%d body=%+v", code, r1)
	}
	e1ID, _ := r1["entry"].(string)
	t1ID, _ := r1["trigger"].(string)
	if e1ID == "" || t1ID == "" {
		t.Fatalf("response missing entry/trigger: %+v", r1)
	}

	sp.mu.Lock()
	e1 := sp.findEntryLocked(e1ID)
	t1 := sp.findTriggerLocked(t1ID)
	sp.mu.Unlock()
	if e1 == nil || e1.Re == nil {
		t.Fatalf("e1 missing Entry.Re: %+v", e1)
	}
	if e1.Text != "帮我按这个告警排查根因并给修复建议" {
		t.Fatalf("e1.Text polluted: %q", e1.Text)
	}
	if e1.Re.Entry != "" || e1.Re.Worker != "" || e1.Re.Excerpt {
		t.Fatalf("e1.Re metadata unexpected: %+v", e1.Re)
	}
	if e1.Re.Who != "Alice" || e1.Re.Text != longQuoteBody {
		t.Fatalf("e1.Re content mismatch: who=%q textRunes=%d wantRunes=%d", e1.Re.Who, utf8.RuneCountInString(e1.Re.Text), utf8.RuneCountInString(longQuoteBody))
	}
	if t1 == nil {
		t.Fatal("trigger t1 missing")
	}

	prompt1 := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{t1})
	if !strings.Contains(prompt1, "[Quoted message from Alice]") ||
		!strings.Contains(prompt1, "尾行结论：建议先切备用集群。") ||
		!strings.Contains(prompt1, "[/Quoted message]") ||
		!strings.Contains(prompt1, "帮我按这个告警排查根因并给修复建议") {
		t.Fatalf("Router prompt lost external quote or user text:\n%s", prompt1)
	}
	if strings.Contains(prompt1, "[spilled;") {
		t.Fatalf("3000-rune external quote must not spill short user instruction:\n%s", prompt1)
	}
	shownTrig1, ok := sp.Show(t1ID)
	if !ok || !strings.Contains(shownTrig1, "[Quoted message from Alice]") || !strings.Contains(shownTrig1, "尾行结论：建议先切备用集群。") {
		t.Fatalf("Show(trigger) missing external quote (ok=%v):\n%s", ok, shownTrig1)
	}
	shownEntry1, ok := sp.Show(e1ID)
	if !ok || !strings.Contains(shownEntry1, "quoted_message (Alice):") || !strings.Contains(shownEntry1, "尾行结论：建议先切备用集群。") {
		t.Fatalf("Show(entry) missing external quote (ok=%v):\n%s", ok, shownEntry1)
	}

	// 3) Coexistence with source_context: both arrive in order without collision or loss.
	srcCtx := "Bob: 今天先看线上稳定性\nAlice: 刚收到网关告警"
	code, r2 := doReq(http.MethodPost, "/api/super/say", map[string]any{
		"text":           "先按方案 B 切流",
		"source_context": srcCtx,
		"quote": map[string]any{
			"who":  "Bob",
			"text": "方案 A：原集群扩容\n方案 B：先切流量到备用集群再排查",
		},
	})
	if code != http.StatusOK {
		t.Fatalf("say with source_context + quote: status=%d body=%+v", code, r2)
	}
	sp.mu.Lock()
	t2 := sp.findTriggerLocked(r2["trigger"].(string))
	sp.mu.Unlock()
	prompt2 := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{t2})
	ctxIdx := strings.Index(prompt2, "Quoted context:\n  Bob: 今天先看线上稳定性")
	qIdx := strings.Index(prompt2, "[Quoted message from Bob]")
	userIdx := strings.Index(prompt2, "先按方案 B 切流")
	if ctxIdx < 0 || qIdx < 0 || userIdx < 0 || !(ctxIdx < qIdx && qIdx < userIdx) {
		t.Fatalf("expected source_context < external quote < user text in Router prompt:\n%s", prompt2)
	}

	// 4) Precedence: when re (or reply_to) is provided alongside quote, in-app re strictly wins.
	calicoMsg, _ := sp.ReplyWithTopic(mainThread, "这是 Calico 的站内回复消息。", "", nil, false, nil, SourceMeta{}, false, "发布讨论")
	code, r3 := doReq(http.MethodPost, "/api/super/say", map[string]any{
		"text": "按站内消息继续",
		"re":   calicoMsg.ID,
		"quote": map[string]any{
			"who":  "ExternalUser",
			"text": "这条外部引用不应覆盖站内 re",
		},
	})
	if code != http.StatusOK {
		t.Fatalf("say with re + quote: status=%d body=%+v", code, r3)
	}
	sp.mu.Lock()
	e3 := sp.findEntryLocked(r3["entry"].(string))
	t3 := sp.findTriggerLocked(r3["trigger"].(string))
	sp.mu.Unlock()
	if e3 == nil || e3.Re == nil || e3.Re.Entry != calicoMsg.ID || e3.Re.Who != "Calico" {
		t.Fatalf("re did not take precedence over quote: %+v", e3.Re)
	}
	if hasTriggerExternalQuote(t3) {
		t.Fatalf("trigger must not carry external quote when re takes precedence: %+v", t3.Meta)
	}

	// reply_to alias also takes precedence over quote.
	code, r3b := doReq(http.MethodPost, "/api/super/say", map[string]any{
		"text":     "reply_to 优先",
		"reply_to": calicoMsg.ID,
		"quote": map[string]any{
			"who":  "ExternalUser",
			"text": "ignored",
		},
	})
	if code != http.StatusOK {
		t.Fatalf("say with reply_to + quote: status=%d body=%+v", code, r3b)
	}
	sp.mu.Lock()
	e3b := sp.findEntryLocked(r3b["entry"].(string))
	sp.mu.Unlock()
	if e3b == nil || e3b.Re == nil || e3b.Re.Entry != calicoMsg.ID {
		t.Fatalf("reply_to did not take precedence over quote: %+v", e3b.Re)
	}

	// Non-existent explicit re still suppresses external quote fallback (deterministic precedence).
	code, r3c := doReq(http.MethodPost, "/api/super/say", map[string]any{
		"text": "不存在的站内 re",
		"re":   "e999999",
		"quote": map[string]any{
			"who":  "ExternalUser",
			"text": "must not leak when explicit re was passed",
		},
	})
	if code != http.StatusOK {
		t.Fatalf("say with missing re + quote: status=%d body=%+v", code, r3c)
	}
	sp.mu.Lock()
	e3c := sp.findEntryLocked(r3c["entry"].(string))
	sp.mu.Unlock()
	if e3c == nil || e3c.Re != nil {
		t.Fatalf("explicit unknown re must not fall back to external quote: %+v", e3c.Re)
	}

	// 5) Quote-only message (empty text + valid external quote) succeeds and stays readable everywhere.
	code, r4 := doReq(http.MethodPost, "/api/super/say", map[string]any{
		"text": "   ",
		"quote": map[string]any{
			"who":  "Carol",
			"text": "请确认周五下午的评审议程\n1. 接口契约\n2. 压测结果",
		},
	})
	if code != http.StatusOK {
		t.Fatalf("quote-only say: status=%d body=%+v", code, r4)
	}
	e4ID := r4["entry"].(string)
	t4ID := r4["trigger"].(string)
	sp.mu.Lock()
	e4 := sp.findEntryLocked(e4ID)
	t4 := sp.findTriggerLocked(t4ID)
	sp.mu.Unlock()
	if e4 == nil || e4.Text != "" || e4.Re == nil || e4.Re.Who != "Carol" {
		t.Fatalf("quote-only entry unexpected: %+v", e4)
	}
	prompt4 := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{t4})
	if !strings.Contains(prompt4, "[Quoted message from Carol]") || !strings.Contains(prompt4, "2. 压测结果") {
		t.Fatalf("quote-only Router prompt missing quote content:\n%s", prompt4)
	}
	histBody4 := formatConversationEntryBody(e4, 400, 10)
	if !strings.Contains(histBody4, "[Quoted Carol]") || !strings.Contains(histBody4, "请确认周五下午的评审议程") {
		t.Fatalf("quote-only conversation history body lost context: %q", histBody4)
	}
	// Replying to the quote-only user entry yields a readable quote preview.
	replyTo4, _ := sp.Reply(mainThread, "已记下议程。", e4ID, nil)
	if replyTo4 == nil || replyTo4.Re == nil || !strings.Contains(replyTo4.Re.Text, "Carol：") {
		t.Fatalf("reply to quote-only entry has empty/bad quote preview: %+v", replyTo4)
	}

	// Empty text with empty/whitespace quote or without quote still fails 400.
	if c, _ := doReq(http.MethodPost, "/api/super/say", map[string]any{"text": "  "}); c != http.StatusBadRequest {
		t.Fatalf("empty text without quote = %d, want 400", c)
	}
	if c, _ := doReq(http.MethodPost, "/api/super/say", map[string]any{
		"text":  "",
		"quote": map[string]any{"who": "Alice", "text": "  \n\t  "},
	}); c != http.StatusBadRequest {
		t.Fatalf("empty text with blank quote = %d, want 400", c)
	}

	// 6) Resend preserves external quote metadata for both normal and quote-only entries.
	sp.mu.Lock()
	t1.Status = "delivered"
	t4.Status = "delivered"
	sp.mu.Unlock()
	resent1ID, _, already, err := sp.ResendEntry(e1ID)
	if err != nil || already || resent1ID == "" {
		t.Fatalf("ResendEntry(e1) = (%q, already=%v, err=%v)", resent1ID, already, err)
	}
	resent4ID, _, already4, err := sp.ResendEntry(e4ID)
	if err != nil || already4 || resent4ID == "" {
		t.Fatalf("ResendEntry(e4) = (%q, already=%v, err=%v)", resent4ID, already4, err)
	}
	sp.mu.Lock()
	rt1 := sp.findTriggerLocked(resent1ID)
	rt4 := sp.findTriggerLocked(resent4ID)
	sp.mu.Unlock()
	if !hasTriggerExternalQuote(rt1) || rt1.Meta[triggerMetaQuoteWho] != "Alice" || rt1.Text != e1.Text {
		t.Fatalf("resent e1 lost external quote or mutated text: text=%q meta=%+v", rt1.Text, rt1.Meta)
	}
	if !hasTriggerExternalQuote(rt4) || rt4.Meta[triggerMetaQuoteWho] != "Carol" || rt4.Text != "" {
		t.Fatalf("resent quote-only e4 lost external quote or duplicated text: text=%q meta=%+v", rt4.Text, rt4.Meta)
	}

	// 7) Oversized quote (> 4000 runes) truncates at 4000 runes cleanly while keeping user text intact.
	hugeQuote := strings.Repeat("长引文段落内容测试", 520) // 4680 runes
	code, r5 := doReq(http.MethodPost, "/api/super/say", map[string]any{
		"text":  "只看最后结论即可",
		"quote": map[string]any{"who": "Dave", "text": hugeQuote},
	})
	if code != http.StatusOK {
		t.Fatalf("oversized quote say: status=%d body=%+v", code, r5)
	}
	sp.mu.Lock()
	e5 := sp.findEntryLocked(r5["entry"].(string))
	t5 := sp.findTriggerLocked(r5["trigger"].(string))
	sp.mu.Unlock()
	if e5 == nil || e5.Re == nil || utf8.RuneCountInString(e5.Re.Text) != externalQuoteMaxRunes || !strings.HasSuffix(e5.Re.Text, "…") {
		t.Fatalf("oversized quote not capped at %d runes: runes=%d", externalQuoteMaxRunes, utf8.RuneCountInString(e5.Re.Text))
	}
	prompt5 := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{t5})
	if !strings.Contains(prompt5, "[Quoted message from Dave]") || !strings.Contains(prompt5, "只看最后结论即可") {
		t.Fatalf("oversized quote delivery lost author or user text")
	}

	// 8) SQLite round-trip preserves Entry.Re and Trigger.Meta with zero schema migrations.
	sp.flush()
	reloaded, err := loadState(db, dir)
	if err != nil {
		t.Fatalf("loadState after flush: %v", err)
	}
	var relE1 *Entry
	for _, e := range reloaded.Entries {
		if e != nil && e.ID == e1ID {
			relE1 = e
			break
		}
	}
	if relE1 == nil || relE1.Re == nil || relE1.Re.Entry != "" || relE1.Re.Who != "Alice" || relE1.Re.Text != longQuoteBody {
		t.Fatalf("reloaded e1 lost structured external quote: %+v", relE1)
	}
	if relT1 := reloaded.trigger(t1ID); relT1 == nil || !hasTriggerExternalQuote(relT1) || relT1.Meta[triggerMetaQuoteWho] != "Alice" {
		t.Fatalf("reloaded t1 lost external quote trigger metadata: %+v", relT1)
	}
}

func TestParseSayExternalQuoteFlags(t *testing.T) {
	t.Parallel()

	body, err := parseSay([]string{
		"帮我跟进一下",
		"--quote-who", "Alice",
		"--quote-text", "第一行\n第二行",
		"--source-label", "Bridge · #dev",
	}, nil, true)
	if err != nil {
		t.Fatalf("parseSay with quote flags: %v", err)
	}
	if body["text"] != "帮我跟进一下" || body["source_label"] != "Bridge · #dev" {
		t.Fatalf("unexpected body: %+v", body)
	}
	q, _ := body["quote"].(map[string]any)
	if q == nil || q["who"] != "Alice" || q["text"] != "第一行\n第二行" {
		t.Fatalf("unexpected quote payload: %+v", q)
	}

	// Quote-only invocation is accepted without positional text.
	qOnly, err := parseSay([]string{"--quote-who", "Bob", "--quote-text", "纯引用内容"}, nil, true)
	if err != nil {
		t.Fatalf("parseSay quote-only: %v", err)
	}
	if qOnly["text"] != "" {
		t.Fatalf("quote-only text = %q, want empty", qOnly["text"])
	}
	qo, _ := qOnly["quote"].(map[string]any)
	if qo == nil || qo["who"] != "Bob" || qo["text"] != "纯引用内容" {
		t.Fatalf("quote-only payload mismatch: %+v", qo)
	}
}
