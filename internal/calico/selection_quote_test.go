package calico

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"unicode/utf8"
)

func TestCleanQuoteExcerpt(t *testing.T) {
	t.Parallel()

	if got := cleanQuoteExcerpt(""); got != "" {
		t.Fatalf("empty = %q, want empty", got)
	}
	if got := cleanQuoteExcerpt("   \r\n\t \x00\x07\x1b  "); got != "" {
		t.Fatalf("whitespace/control only = %q, want empty", got)
	}
	if got := cleanQuoteExcerpt("  第一行\r\n\t第二行\x00   第三列  "); got != "第一行 第二行 第三列" {
		t.Fatalf("normalized = %q, want %q", got, "第一行 第二行 第三列")
	}

	exact300 := strings.Repeat("测", quoteExcerptMaxRunes)
	if got := cleanQuoteExcerpt(exact300); got != exact300 || utf8.RuneCountInString(got) != quoteExcerptMaxRunes {
		t.Fatalf("exact 300 runes altered: len=%d", utf8.RuneCountInString(got))
	}

	over := strings.Repeat("字", quoteExcerptMaxRunes+45)
	got := cleanQuoteExcerpt(over)
	if n := utf8.RuneCountInString(got); n != quoteExcerptMaxRunes {
		t.Fatalf("truncated rune count = %d, want %d", n, quoteExcerptMaxRunes)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("truncated excerpt should end with ellipsis, got tail %q", got[len(got)-6:])
	}
}

func TestQuoteLegacyJSONBackwardCompat(t *testing.T) {
	t.Parallel()

	const legacyJSON = `{"entry":"e12","worker":"wk1","who":"Calico","text":"旧版引用消息","source_label":"Bridge","source_url":"https://example.com/m/12","source_handoff":true}`
	var q Quote
	if err := json.Unmarshal([]byte(legacyJSON), &q); err != nil {
		t.Fatalf("unmarshal legacy quote: %v", err)
	}
	if q.Excerpt {
		t.Fatalf("legacy quote decoded Excerpt=true, want false")
	}
	if q.Entry != "e12" || q.Worker != "wk1" || q.Who != "Calico" || q.Text != "旧版引用消息" || q.SourceLabel != "Bridge" || q.SourceURL != "https://example.com/m/12" || !q.SourceHandoff {
		t.Fatalf("legacy quote fields mismatch: %+v", q)
	}
	raw, err := json.Marshal(q)
	if err != nil {
		t.Fatalf("marshal legacy quote: %v", err)
	}
	if strings.Contains(string(raw), `"excerpt"`) {
		t.Fatalf("Excerpt=false should be omitted from JSON, got %s", raw)
	}

	q.Excerpt = true
	rawExcerpt, err := json.Marshal(q)
	if err != nil {
		t.Fatalf("marshal excerpt quote: %v", err)
	}
	if !strings.Contains(string(rawExcerpt), `"excerpt":true`) {
		t.Fatalf("Excerpt=true missing from JSON: %s", rawExcerpt)
	}
}

func TestSuperSaySelectionQuoteExcerpt(t *testing.T) {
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

	postSay := func(body map[string]any) (int, map[string]any) {
		b, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/api/super/say", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer test-tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// Seed a Calico message carrying external source metadata and a topic.
	calicoMsg, _ := sp.ReplyWithTopic(
		mainThread,
		"第一段说明架构方案。\n\n第二段关键结论：缓存淘汰阈值建议设为 256MB，避免高频抖动。\n\n第三段是后续计划。",
		"", nil, false, nil,
		SourceMeta{
			Label:   "External · #arch",
			URL:     "https://example.com/thread/42",
			Handoff: true,
		},
		false, "缓存优化",
	)

	// 1) Excerpt quote on Calico message: preserves metadata, inherits topic automatically, uses excerpt trigger header.
	code, r1 := postSay(map[string]any{
		"text":          "为什么是 256MB 而不是 512MB？",
		"re":            calicoMsg.ID,
		"quote_text":    "  缓存淘汰阈值建议设为 256MB，\n\t避免高频抖动。\x00 ",
		"client_msg_id": "sel-q-1",
	})
	if code != http.StatusOK {
		t.Fatalf("say excerpt on calico: status=%d body=%+v", code, r1)
	}
	e1ID := r1["entry"].(string)
	t1ID := r1["trigger"].(string)

	sp.mu.Lock()
	e1 := sp.findEntryLocked(e1ID)
	t1 := sp.findTriggerLocked(t1ID)
	rebuilt1 := sp.rebuildChatTriggerTextLocked(e1)
	sp.mu.Unlock()

	if e1 == nil || e1.Re == nil {
		t.Fatalf("e1 missing Re: %+v", e1)
	}
	wantExcerpt := "缓存淘汰阈值建议设为 256MB， 避免高频抖动。"
	if !e1.Re.Excerpt || e1.Re.Text != wantExcerpt {
		t.Fatalf("e1.Re = %+v, want Excerpt=true Text=%q", e1.Re, wantExcerpt)
	}
	if e1.Re.Entry != calicoMsg.ID || e1.Re.Who != "Calico" {
		t.Fatalf("e1.Re target mismatch: %+v", e1.Re)
	}
	if e1.Re.SourceLabel != "External · #arch" || e1.Re.SourceURL != "https://example.com/thread/42" || !e1.Re.SourceHandoff {
		t.Fatalf("e1.Re source metadata lost: %+v", e1.Re)
	}
	if e1.Topic != "缓存优化" {
		t.Fatalf("e1.Topic = %q, want inherited topic 缓存优化", e1.Topic)
	}
	if t1 == nil || t1.Topic != "缓存优化" {
		t.Fatalf("t1 = %+v, want inherited topic 缓存优化", t1)
	}
	wantPrefix1 := `[In reply to an excerpt from what you said earlier: "` + wantExcerpt + `"]` + "\n"
	if !strings.HasPrefix(t1.Text, wantPrefix1) {
		t.Fatalf("t1.Text = %q, want prefix %q", t1.Text, wantPrefix1)
	}
	if rebuilt1 != t1.Text {
		t.Fatalf("rebuildChatTriggerTextLocked mismatch:\ngot:  %q\nwant: %q", rebuilt1, t1.Text)
	}

	// 2) Excerpt quote on human's own message uses "from what the human said earlier" and inherits topic along chain.
	code, r2 := postSay(map[string]any{
		"text":          "补充：机器内存只有 2G",
		"re":            e1ID,
		"quote_text":    "而不是 512MB",
		"client_msg_id": "sel-q-2",
	})
	if code != http.StatusOK {
		t.Fatalf("say excerpt on user: status=%d body=%+v", code, r2)
	}
	sp.mu.Lock()
	e2 := sp.findEntryLocked(r2["entry"].(string))
	t2 := sp.findTriggerLocked(r2["trigger"].(string))
	sp.mu.Unlock()
	if e2 == nil || e2.Re == nil || !e2.Re.Excerpt || e2.Re.Who != "你" || e2.Re.Entry != e1ID || e2.Re.Text != "而不是 512MB" {
		t.Fatalf("e2.Re = %+v", e2)
	}
	if e2.Topic != "缓存优化" || t2 == nil || t2.Topic != "缓存优化" {
		t.Fatalf("e2/t2 topic not inherited: e2=%q t2=%+v", e2.Topic, t2)
	}
	wantPrefix2 := `[In reply to an excerpt from what the human said earlier: "而不是 512MB"]` + "\n"
	if !strings.HasPrefix(t2.Text, wantPrefix2) {
		t.Fatalf("t2.Text = %q, want prefix %q", t2.Text, wantPrefix2)
	}

	// 3) Overlong quote_text is capped at 300 runes cleanly.
	longQuote := strings.Repeat("长", 340)
	code, r3 := postSay(map[string]any{
		"text":          "看看这段",
		"re":            calicoMsg.ID,
		"quote_text":    longQuote,
		"client_msg_id": "sel-q-3",
	})
	if code != http.StatusOK {
		t.Fatalf("say long excerpt: status=%d body=%+v", code, r3)
	}
	sp.mu.Lock()
	e3 := sp.findEntryLocked(r3["entry"].(string))
	t3 := sp.findTriggerLocked(r3["trigger"].(string))
	sp.mu.Unlock()
	if e3 == nil || e3.Re == nil || !e3.Re.Excerpt {
		t.Fatalf("e3.Re = %+v, want Excerpt=true", e3)
	}
	if n := utf8.RuneCountInString(e3.Re.Text); n != quoteExcerptMaxRunes || !strings.HasSuffix(e3.Re.Text, "…") {
		t.Fatalf("e3.Re.Text not capped cleanly: runes=%d text=%q", n, e3.Re.Text)
	}
	if t3 == nil || !strings.Contains(t3.Text, e3.Re.Text) || !strings.HasPrefix(t3.Text, "[In reply to an excerpt from what you said earlier: ") {
		t.Fatalf("t3.Text = %q", t3.Text)
	}

	// 4) Whitespace/control-only quote_text degrades to whole-message quote with legacy trigger format.
	code, r4 := postSay(map[string]any{
		"text":          "按整条引用走",
		"re":            calicoMsg.ID,
		"quote_text":    "   \n\t\x00  ",
		"client_msg_id": "sel-q-4",
	})
	if code != http.StatusOK {
		t.Fatalf("say blank quote_text: status=%d body=%+v", code, r4)
	}
	sp.mu.Lock()
	e4 := sp.findEntryLocked(r4["entry"].(string))
	t4 := sp.findTriggerLocked(r4["trigger"].(string))
	sp.mu.Unlock()
	if e4 == nil || e4.Re == nil || e4.Re.Excerpt {
		t.Fatalf("blank quote_text should degrade to non-excerpt quote, got %+v", e4)
	}
	if !strings.Contains(e4.Re.Text, "第一段说明架构方案") || !strings.Contains(e4.Re.Text, "第三段是后续计划") {
		t.Fatalf("degraded quote text should keep full target message, got %q", e4.Re.Text)
	}
	if t4 == nil || !strings.HasPrefix(t4.Text, `[In reply to what you said earlier: "`) {
		t.Fatalf("degraded trigger text should use legacy prefix, got %q", t4.Text)
	}

	// 5) Excerpt quote reply against --opt and --check cards still auto-settles pending state.
	optCard, _ := sp.ReplyWithTopic(
		mainThread,
		"夜间基准已经跑完，有两个上线选项：先灰度 10% 或直接全量。",
		"", []string{"先灰度 10%", "直接全量"}, false, nil, SourceMeta{}, false, "发布审批",
	)
	checkCard, _ := sp.ReplyWithTopic(
		mainThread,
		"已产出改动清单，请确认文档链接和回滚步骤是否完整。",
		"", nil, true, nil, SourceMeta{}, false, "文档核查",
	)

	code, rOpt := postSay(map[string]any{
		"text":          "按 5% 先小流灰度观察一小时",
		"re":            optCard.ID,
		"quote_text":    "先灰度 10%",
		"client_msg_id": "sel-q-opt",
	})
	if code != http.StatusOK {
		t.Fatalf("excerpt reply to --opt card: status=%d body=%+v", code, rOpt)
	}
	code, rCheck := postSay(map[string]any{
		"text":          "回滚步骤已确认无误",
		"re":            checkCard.ID,
		"quote_text":    "回滚步骤是否完整",
		"client_msg_id": "sel-q-check",
	})
	if code != http.StatusOK {
		t.Fatalf("excerpt reply to --check card: status=%d body=%+v", code, rCheck)
	}

	sp.mu.Lock()
	optAfter := sp.findEntryLocked(optCard.ID)
	checkAfter := sp.findEntryLocked(checkCard.ID)
	optReply := sp.findEntryLocked(rOpt["entry"].(string))
	checkReply := sp.findEntryLocked(rCheck["entry"].(string))
	pend := sp.pendingLocked(optCard.At)
	sp.mu.Unlock()

	if optAfter.Pick == nil || optAfter.Pick.State != "custom" {
		t.Fatalf("--opt card not settled on excerpt reply: %+v", optAfter.Pick)
	}
	if checkAfter.Pick == nil || checkAfter.Pick.State != "custom" {
		t.Fatalf("--check card not settled on excerpt reply: %+v", checkAfter.Pick)
	}
	for _, p := range pend {
		if p.ID == optCard.ID || p.ID == checkCard.ID {
			t.Fatalf("card %s still pending after excerpt reply", p.ID)
		}
	}
	if optReply == nil || optReply.Re == nil || !optReply.Re.Excerpt || optReply.Re.Text != "先灰度 10%" || optReply.Topic != "发布审批" {
		t.Fatalf("optReply = %+v", optReply)
	}
	if checkReply == nil || checkReply.Re == nil || !checkReply.Re.Excerpt || checkReply.Re.Text != "回滚步骤是否完整" || checkReply.Topic != "文档核查" {
		t.Fatalf("checkReply = %+v", checkReply)
	}

	// 6) quote_text without valid target entry leaves Re nil without erroring.
	code, rNoTarget := postSay(map[string]any{
		"text":          "没有有效引用目标",
		"re":            "e999999",
		"quote_text":    "孤立摘录",
		"client_msg_id": "sel-q-none",
	})
	if code != http.StatusOK {
		t.Fatalf("say unknown target: status=%d body=%+v", code, rNoTarget)
	}
	sp.mu.Lock()
	eNoTarget := sp.findEntryLocked(rNoTarget["entry"].(string))
	sp.mu.Unlock()
	if eNoTarget == nil || eNoTarget.Re != nil {
		t.Fatalf("unknown target should yield Re=nil, got %+v", eNoTarget)
	}
}
