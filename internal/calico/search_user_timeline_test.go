package calico

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSuperSearchRoleUserTimelinePaginationAndQuery(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)

	base := time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local)
	addEntry := func(e *Entry) *Entry {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		e.ID = sp.st.nextID("e")
		sp.st.Entries = append(sp.st.Entries, e)
		sp.changedLocked()
		return e
	}

	// 1. Seed very old user & calico entries that will be trimmed from memory (>600 entries back).
	eOldUserTopic := addEntry(&Entry{
		Role:   "user",
		Thread: mainThread,
		Topic:  "搜索目录设计",
		Text:   "先把个人时间线目录做到搜索空态里，方便回头翻历史提问\n\n[The human picked where this runs: spawn with --kind codex]",
		At:     base.Add(1 * time.Minute),
	})
	eOldCalicoParent := addEntry(&Entry{
		Role:   "calico",
		Thread: mainThread,
		Topic:  "发布流水线",
		Text:   "这是一段很长的 Calico 回复，包含 calico_only_sentinel 和 时间线关键词 以及排查细节。",
		At:     base.Add(2 * time.Minute),
	})
	eOldInPlace := addEntry(&Entry{
		Role:    "user",
		Thread:  mainThread,
		InPlace: true,
		Re:      &Quote{Entry: eOldCalicoParent.ID, Who: "Calico", Text: "calico_only_sentinel"},
		Text:    "就地确认：时间线关键词 按方案 A 落地",
		At:      base.Add(3 * time.Minute),
	})
	// Orphan in-place user reply whose parent does not exist -> must be skipped cleanly.
	addEntry(&Entry{
		Role:    "user",
		Thread:  mainThread,
		InPlace: true,
		Re:      &Quote{Entry: "e999999", Who: "Calico", Text: "missing parent"},
		Text:    "孤儿就地回复不应出现 时间线关键词",
		At:      base.Add(4 * time.Minute),
	})
	// User reply quoting Calico's unique word without writing it themselves.
	eQuoteOnlyUser := addEntry(&Entry{
		Role:   "user",
		Thread: mainThread,
		Re:     &Quote{Entry: eOldCalicoParent.ID, Who: "Calico", Text: "calico_only_sentinel"},
		Text:   "好的收到，先这样推进",
		At:     base.Add(5 * time.Minute),
	})
	// Non-main thread user message -> excluded from chat:main, included for explicit thread.
	eOtherThreadUser := addEntry(&Entry{
		Role:   "user",
		Thread: "github:org/repo#99",
		Topic:  "外部线程",
		Text:   "跨线程提问 时间线关键词",
		At:     base.Add(6 * time.Minute),
	})
	// System event noise -> always excluded.
	addEntry(&Entry{
		Role:   "event",
		Thread: mainThread,
		Text:   "worker 时间线关键词 完成了一轮",
		At:     base.Add(7 * time.Minute),
	})

	// 2. Push 700 filler entries (35 user + 665 calico/event) so old entries fall far outside the 600-entry window.
	var expectedMainUserIDs []string
	expectedMainUserIDs = append(expectedMainUserIDs, eOldUserTopic.ID, eOldInPlace.ID, eQuoteOnlyUser.ID)
	for i := 0; i < 700; i++ {
		if i%20 == 0 {
			u := addEntry(&Entry{
				Role:   "user",
				Thread: mainThread,
				Topic:  fmt.Sprintf("批次主题-%02d", i/20),
				Text:   fmt.Sprintf("用户历史消息 #%02d 核对时间线关键词与分页", i/20),
				At:     base.Add(time.Duration(20+i) * time.Minute),
			})
			expectedMainUserIDs = append(expectedMainUserIDs, u.ID)
		} else if i%5 == 0 {
			addEntry(&Entry{
				Role:   "calico",
				Thread: mainThread,
				Text:   fmt.Sprintf("Calico 长回复 #%03d 提及时间线关键词与归档状态", i),
				At:     base.Add(time.Duration(20+i) * time.Minute),
			})
		} else {
			addEntry(&Entry{
				Role:   "event",
				Thread: mainThread,
				Text:   fmt.Sprintf("worker-%d finished", i),
				At:     base.Add(time.Duration(20+i) * time.Minute),
			})
		}
	}
	sp.flush()

	// Confirm very old user entries were trimmed from in-memory window.
	sp.mu.Lock()
	for _, e := range sp.st.Entries {
		if e.ID == eOldUserTopic.ID || e.ID == eOldInPlace.ID {
			sp.mu.Unlock()
			t.Fatalf("expected %s to be trimmed out of memory window", e.ID)
		}
	}
	sp.mu.Unlock()

	// 3. Append a brand-new UNFLUSHED user message right before querying.
	eNewestUser := addEntry(&Entry{
		Role:   "user",
		Thread: mainThread,
		Topic:  "最新提问",
		Text:   "刚发出的最新消息，验证未刷盘也能立刻出现在时间线顶部（含 bigram 示例机组）",
		At:     base.Add(2000 * time.Minute),
	})
	expectedMainUserIDs = append(expectedMainUserIDs, eNewestUser.ID)
	slices.Reverse(expectedMainUserIDs) // expected newest-first (n DESC)

	// 4. Verify SQLite query planner uses the entries_user_thread_n partial index (zero full-table scan).
	qSQL, qArgs := entryUserTimelineQuery(mainThread, 20, 0)
	planRows, err := db.Query("EXPLAIN QUERY PLAN "+qSQL, qArgs...)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
	}
	var planLines []string
	for planRows.Next() {
		var id, parent, notused int
		var detail string
		if err := planRows.Scan(&id, &parent, &notused, &detail); err != nil {
			planRows.Close()
			t.Fatalf("scan plan: %v", err)
		}
		planLines = append(planLines, detail)
	}
	planRows.Close()
	planText := strings.Join(planLines, "\n")
	if !strings.Contains(planText, "entries_user_thread_n") {
		t.Fatalf("expected EXPLAIN QUERY PLAN to use entries_user_thread_n, got:\n%s", planText)
	}

	getSearch := func(raw string) SearchResult {
		t.Helper()
		rec := call("GET", "/api/super/search?"+raw, nil)
		if rec.Code != 200 {
			t.Fatalf("GET /api/super/search?%s = %d: %s", raw, rec.Code, rec.Body.String())
		}
		var out SearchResult
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode search result: %v", err)
		}
		return out
	}

	// 5. Empty query WITHOUT role=user must preserve existing empty response contract.
	if emptyRes := getSearch("q="); len(emptyRes.Results) != 0 || emptyRes.Total != 0 || emptyRes.HasMore {
		t.Fatalf("empty query without role must stay empty, got %+v", emptyRes)
	}

	// 6. Empty query WITH role=user paginates ALL user messages in strict n DESC order via cursor.
	var pagedIDs []string
	seen := map[string]bool{}
	cursor := ""
	pages := 0
	var oldInPlaceHit, oldTopicHit *SearchHit
	for {
		raw := "role=user&limit=10"
		if cursor != "" {
			raw += "&cursor=" + url.QueryEscape(cursor)
		}
		res := getSearch(raw)
		pages++
		if pages > 10 {
			t.Fatalf("timeline pagination did not terminate after 10 pages")
		}
		for i := range res.Results {
			h := res.Results[i]
			if h.Role != "user" {
				t.Fatalf("role=user timeline leaked non-user role %q: %+v", h.Role, h)
			}
			if seen[h.ID] {
				t.Fatalf("duplicate hit %s across pages", h.ID)
			}
			seen[h.ID] = true
			pagedIDs = append(pagedIDs, h.ID)
			if h.ID == eOldInPlace.ID {
				cp := h
				oldInPlaceHit = &cp
			}
			if h.ID == eOldUserTopic.ID {
				cp := h
				oldTopicHit = &cp
			}
		}
		if !res.HasMore {
			if res.NextCursor != "" {
				t.Fatalf("expected empty next_cursor when has_more=false, got %q", res.NextCursor)
			}
			break
		}
		if res.NextCursor == "" {
			t.Fatalf("expected non-empty next_cursor when has_more=true")
		}
		cursor = res.NextCursor
	}
	if !slices.Equal(pagedIDs, expectedMainUserIDs) {
		t.Fatalf("paginated user timeline IDs mismatch:\ngot (%d):  %v\nwant (%d): %v", len(pagedIDs), pagedIDs, len(expectedMainUserIDs), expectedMainUserIDs)
	}
	if oldInPlaceHit == nil || !oldInPlaceHit.InPlace || oldInPlaceHit.TargetID != eOldCalicoParent.ID || oldInPlaceHit.Topic != "发布流水线" {
		t.Fatalf("in-place user reply hit mismatch: %+v", oldInPlaceHit)
	}
	if oldTopicHit == nil || oldTopicHit.Topic != "搜索目录设计" || strings.Contains(oldTopicHit.Snippet, "The human picked") {
		t.Fatalf("old user topic hit mismatch or hub hint leaked: %+v", oldTopicHit)
	}

	// Legacy offset= query param was removed; pagination is cursor-only so offset=10 starts from page 1.
	offPage := getSearch("role=user&limit=5&offset=10")
	if len(offPage.Results) != 5 || !slices.Equal(
		[]string{offPage.Results[0].ID, offPage.Results[1].ID, offPage.Results[2].ID, offPage.Results[3].ID, offPage.Results[4].ID},
		expectedMainUserIDs[:5],
	) {
		t.Fatalf("removed offset= param should be ignored (start at page 1): got %+v, want %v", offPage.Results, expectedMainUserIDs[:5])
	}

	// Clean-state timeline query must not unconditionally trigger flush().
	flushCalls := 0
	sp.mu.Lock()
	sp.flushSaveFn = func(db *sql.DB, st *State, del []string, cache *flushCache) (map[string]string, error) {
		flushCalls++
		return saveStateCachedWithSearchDelta(db, st, del, cache)
	}
	sp.mu.Unlock()
	_ = getSearch("role=user&limit=5")
	if flushCalls != 0 {
		t.Fatalf("clean-state searchUserTimeline flushed %d times, want 0", flushCalls)
	}
	sp.mu.Lock()
	sp.flushSaveFn = nil
	sp.mu.Unlock()

	// Explicit thread timeline returns only that thread's user messages.
	otherThreadRes := getSearch("role=user&thread=" + url.QueryEscape("github:org/repo#99"))
	if len(otherThreadRes.Results) != 1 || otherThreadRes.Results[0].ID != eOtherThreadUser.ID {
		t.Fatalf("non-main thread user timeline mismatch: %+v", otherThreadRes)
	}

	// 7. Keyword search WITH role=user filters out Calico replies, events, and quote-only Calico noise.
	kwUser := getSearch("q=" + url.QueryEscape("时间线关键词") + "&role=user&limit=50")
	if kwUser.Total != 36 || len(kwUser.Results) != 36 {
		t.Fatalf("role=user keyword search count = %d/%d, want 36 (35 batch + 1 in-place, excluding calico/event/orphan/other-thread)", len(kwUser.Results), kwUser.Total)
	}
	for i, h := range kwUser.Results {
		if h.Role != "user" {
			t.Fatalf("role=user keyword search leaked non-user role at %d: %+v", i, h)
		}
		if h.ID == eOldCalicoParent.ID || h.ID == eOtherThreadUser.ID {
			t.Fatalf("role=user keyword search leaked excluded entry %s", h.ID)
		}
	}
	// Last hit should be the old in-place reply with jump target + inherited topic.
	lastKw := kwUser.Results[len(kwUser.Results)-1]
	if lastKw.ID != eOldInPlace.ID || !lastKw.InPlace || lastKw.TargetID != eOldCalicoParent.ID || lastKw.Topic != "发布流水线" {
		t.Fatalf("role=user keyword search in-place hit mismatch: %+v", lastKw)
	}

	// Keyword appearing ONLY in Calico's message & user's quoted e.Re.Text must NOT match role=user.
	if quoteLeak := getSearch("q=calico_only_sentinel&role=user"); quoteLeak.Total != 0 || len(quoteLeak.Results) != 0 {
		t.Fatalf("role=user must not match keyword that only exists in Calico reply / quoted re.text, got %+v", quoteLeak)
	}
	// Default (no role filter) STILL finds Calico's message cleanly!
	if defaultHit := getSearch("q=calico_only_sentinel"); defaultHit.Total == 0 || defaultHit.Results[0].ID != eOldCalicoParent.ID {
		t.Fatalf("default search regression for calico_only_sentinel: %+v", defaultHit)
	}

	// CJK bigram fallback under role=user still recalls user's message ("示例机组" via query "示例文本").
	if fbHit := getSearch("q=" + url.QueryEscape("示例文本") + "&role=user"); fbHit.Total < 1 || fbHit.Results[0].ID != eNewestUser.ID {
		t.Fatalf("role=user CJK bigram fallback failed: %+v", fbHit)
	}

	// scope=all&role=user must still restrict to user entries only.
	if allRole := getSearch("scope=all&role=user&q=" + url.QueryEscape("时间线关键词") + "&limit=5"); len(allRole.Results) != 5 {
		t.Fatalf("scope=all&role=user returned %d hits, want 5", len(allRole.Results))
	} else {
		for _, h := range allRole.Results {
			if h.Kind != searchKindEntry || h.Role != "user" {
				t.Fatalf("scope=all&role=user leaked non-user hit: %+v", h)
			}
		}
	}

	// Topic scope search remains completely unaffected.
	if tpRes := getSearch("scope=topic&q=" + url.QueryEscape("搜索目录设计")); tpRes.Total < 1 || tpRes.Results[0].Kind != searchKindTopic {
		t.Fatalf("topic scope regression: %+v", tpRes)
	}
}

func TestSuperSearchSnippetHygieneNoEmojiNoLocalPathsNoTriggerNoise(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)

	base := time.Date(2026, 12, 7, 10, 0, 0, 0, time.Local)
	addUser := func(text string, mins int) *Entry {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		e := &Entry{
			ID:     sp.st.nextID("e"),
			Role:   "user",
			Thread: mainThread,
			Text:   text,
			At:     base.Add(time.Duration(mins) * time.Minute),
		}
		sp.st.Entries = append(sp.st.Entries, e)
		sp.changedLocked()
		return e
	}

	eAttOnly := addUser("附件：\n/home/alex/.calico/uploads/20261207/ec2cd5-ScreenRecording_demo.mp4", 1)
	eTextAtt := addUser("帮我看下图表\n\n附件：\n/data/home/alex/.calico/uploads/20261207/a1b2c3-perf_chart.png\n\n[The human picked where this runs: spawn]", 2)
	eImgTok := addUser("[image:/home/alex/.calico/uploads/20261207/b2c3d4-shot.png]", 3)
	eInlinePath := addUser("帮我分析 /home/alex/.calico/uploads/20261207/c3d4e5-trace.log 里的报错", 4)
	eAutoFlag := addUser("【经飞书 Flag 静默标记触发（研发群 · 小明）】请帮我跟进 v0.4.14 发版", 5)
	eStackedMeta := addUser("【群只读反馈 · 用户群】【自动转发】按钮错位请核查", 6)
	eEnMeta := addUser("[Auto-triggered via Flag (Ops)] Check latency spike", 7)
	eHumanTag := addUser("【调研】对照长运行会话设计", 8)
	eMetaPlusAtt := addUser("【经飞书 Flag 静默标记触发（研发群）】\n\n附件：\n/home/alex/.calico/uploads/20261207/d4e5f6-spec.pdf", 9)
	eMetaOnly := addUser("【经飞书 Flag 静默标记触发（研发群）】", 10)
	eTildePaths := addUser("对比 ~/.calico/uploads/20261207/e5f6a7-before.png 和 ~/.calico/images/0123abcd.png", 11)

	getSearch := func(raw string) SearchResult {
		t.Helper()
		rec := call("GET", "/api/super/search?"+raw, nil)
		if rec.Code != 200 {
			t.Fatalf("GET /api/super/search?%s = %d: %s", raw, rec.Code, rec.Body.String())
		}
		var out SearchResult
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return out
	}

	tl := getSearch("role=user&limit=30")
	byID := map[string]string{}
	for _, h := range tl.Results {
		byID[h.ID] = h.Snippet
		if strings.Contains(h.Snippet, "📎") {
			t.Fatalf("hit %s leaked paperclip emoji: %q", h.ID, h.Snippet)
		}
		if strings.Contains(h.Snippet, ".calico/uploads") || strings.Contains(h.Snippet, ".calico/images") || strings.Contains(h.Snippet, "/home/alex/") {
			t.Fatalf("hit %s leaked local upload path: %q", h.ID, h.Snippet)
		}
		if strings.Contains(h.Snippet, "[The human picked") {
			t.Fatalf("hit %s leaked hub pick hint: %q", h.ID, h.Snippet)
		}
	}

	if got := byID[eAttOnly.ID]; got != "附件：ScreenRecording_demo.mp4" {
		t.Fatalf("attachment-only snippet = %q, want %q", got, "附件：ScreenRecording_demo.mp4")
	}
	if got := byID[eTextAtt.ID]; got != "帮我看下图表 附件：perf_chart.png" {
		t.Fatalf("text+attachment snippet = %q, want %q", got, "帮我看下图表 附件：perf_chart.png")
	}
	if got := byID[eImgTok.ID]; got != "附件：shot.png" {
		t.Fatalf("image token snippet = %q, want %q", got, "附件：shot.png")
	}
	if got := byID[eInlinePath.ID]; got != "帮我分析 trace.log 里的报错" {
		t.Fatalf("inline upload path snippet = %q, want %q", got, "帮我分析 trace.log 里的报错")
	}
	if got := byID[eAutoFlag.ID]; got != "请帮我跟进 v0.4.14 发版" {
		t.Fatalf("auto flag trigger snippet = %q, want %q", got, "请帮我跟进 v0.4.14 发版")
	}
	if got := byID[eStackedMeta.ID]; got != "按钮错位请核查" {
		t.Fatalf("stacked meta prefix snippet = %q, want %q", got, "按钮错位请核查")
	}
	if got := byID[eEnMeta.ID]; got != "Check latency spike" {
		t.Fatalf("english auto-trigger snippet = %q, want %q", got, "Check latency spike")
	}
	if got := byID[eHumanTag.ID]; got != "【调研】对照长运行会话设计" {
		t.Fatalf("human bracket tag must be preserved, got %q", got)
	}
	if got := byID[eMetaPlusAtt.ID]; got != "附件：spec.pdf" {
		t.Fatalf("meta prefix + attachment snippet = %q, want %q", got, "附件：spec.pdf")
	}
	if got := byID[eMetaOnly.ID]; got == "" {
		t.Fatalf("standalone meta prefix must not collapse to empty string")
	}
	if got := byID[eTildePaths.ID]; got != "对比 before.png 和 0123abcd.png" {
		t.Fatalf("~/.calico upload and image paths snippet = %q, want %q", got, "对比 before.png 和 0123abcd.png")
	}

	// Keyword search by attachment filename still matches and stays free of emoji & local paths.
	kw := getSearch("q=perf_chart.png&role=user")
	if len(kw.Results) != 1 || kw.Results[0].ID != eTextAtt.ID {
		t.Fatalf("filename keyword search failed: %+v", kw)
	}
	if strings.Contains(kw.Results[0].Snippet, "📎") || strings.Contains(kw.Results[0].Snippet, ".calico/uploads") {
		t.Fatalf("keyword search snippet leaked emoji or local path: %q", kw.Results[0].Snippet)
	}
}

func TestSuperSearchUserTimelineReplySnippetMatchingAndHygiene(t *testing.T) {
	t.Parallel()
	sp, db, call := newPendingTestEnv(t)

	base := time.Date(2026, 12, 10, 10, 0, 0, 0, time.Local)
	addEntry := func(e *Entry) *Entry {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		e.ID = sp.st.nextID("e")
		sp.st.Entries = append(sp.st.Entries, e)
		sp.changedLocked()
		return e
	}

	// 1. Direct re.entry match with multiple replies -> picks the LATEST direct reply,
	//    and cleans Markdown heading/bold/link/metrics/callout/routing/local path noise.
	uDirect := addEntry(&Entry{
		Role: "user", Thread: mainThread, Topic: "性能压测",
		Text: "跑完回归后给我看延迟和通过率", At: base.Add(1 * time.Minute),
	})
	addEntry(&Entry{
		Role: "calico", Thread: mainThread, Topic: "性能压测",
		Re:   &Quote{Entry: uDirect.ID, Who: "你"},
		Text: "收到，正在拉起压测脚本。", At: base.Add(2 * time.Minute),
	})
	addEntry(&Entry{
		Role: "calico", Thread: mainThread, Topic: "性能压测",
		Re:   &Quote{Entry: uDirect.ID, Who: "你"},
		Text: "【受控回群指引】\n### 压测结论\n已完成 **全量回归**，见 [压测报告](https://example.com/r) 及 /Users/alex/work/perf_report.md：\n\n```metrics\nP99 延迟 | 28ms | -14ms\n通过率 | 100% | 24/24\n```\n\n```svg\n<svg viewBox=\"0 0 100 100\"><rect width=\"100\" height=\"100\"/></svg>\n```",
		At:   base.Add(3 * time.Minute),
	})

	// 2. Direct turn_origin match (unquoted reply) with metrics-only body & topic inheritance.
	uOrigin := addEntry(&Entry{
		Role: "user", Thread: mainThread,
		Text: "对比下优化前后的 RSS", At: base.Add(4 * time.Minute),
	})
	addEntry(&Entry{
		Role: "calico", Thread: mainThread, Topic: "内存排查",
		TurnOrigin: uOrigin.ID,
		Text:       "```metrics\n常驻内存 | 42MB | -18%\n堆分配 | 12MB | 稳定\n```",
		At:         base.Add(5 * time.Minute),
	})

	// 3. Sequential main-timeline match: skips event noise, peer-note, quota-switch,
	//    and worker/timer quotes, then picks first real Calico reply.
	uSeq := addEntry(&Entry{
		Role: "user", Thread: mainThread, Topic: "搜索体验",
		Text: "Cmd+K 打开后空态能直接看到最近提问吗？", At: base.Add(6 * time.Minute),
	})
	addEntry(&Entry{
		Role: "event", Thread: mainThread, Tone: "done", Ref: "wk-1",
		Text: "worker-1 finished unrelated build", At: base.Add(7 * time.Minute),
	})
	addEntry(&Entry{
		Role: "calico", Thread: mainThread, Tone: "peer-note",
		Text: "好友来信通知不应混入回复摘要", At: base.Add(8 * time.Minute),
	})
	addEntry(&Entry{
		Role: "calico", Thread: mainThread, Tone: "quota-switch",
		SwitchOptions: []RouterSwitchOption{{Label: "切换模型"}},
		Text:          "额度已用尽，请切换模型", At: base.Add(9 * time.Minute),
	})
	addEntry(&Entry{
		Role: "calico", Thread: mainThread,
		Re:   &Quote{Worker: "wk-1", Who: "wk-1"},
		Text: "Worker 汇报不应串台", At: base.Add(10 * time.Minute),
	})
	addEntry(&Entry{
		Role: "calico", Thread: mainThread, Topic: "搜索体验",
		Text: "> [!NOTE]\n可以，已把 **最近提问** 放在空态首组，并附上单行摘要。\n\n```go\nfmt.Println(\"hidden code body\")\n```",
		At:   base.Add(11 * time.Minute),
	})

	// 4. Cross-topic guard: next Calico reply belongs to a different topic -> must NOT match.
	uCrossTopic := addEntry(&Entry{
		Role: "user", Thread: mainThread, Topic: "发布流程",
		Text: "发版脚本今天先别动", At: base.Add(12 * time.Minute),
	})
	addEntry(&Entry{
		Role: "calico", Thread: mainThread, Topic: "数据库迁移",
		Text: "数据库索引重建已经完成", At: base.Add(13 * time.Minute),
	})

	// 5. Silent-ack prompt followed by proactive Calico message -> must NOT match.
	uSilent := addEntry(&Entry{
		Role: "user", Thread: mainThread, SilentAck: true,
		Text: "收到，辛苦", At: base.Add(14 * time.Minute),
	})
	addEntry(&Entry{
		Role: "calico", Thread: mainThread,
		Text: "顺便提醒一下明天的例行巡检", At: base.Add(15 * time.Minute),
	})

	// 6. Unanswered latest prompt -> must have empty reply_snippet (omitted in JSON).
	uUnanswered := addEntry(&Entry{
		Role: "user", Thread: mainThread, Topic: "新需求",
		Text: "帮我看看下周排期", At: base.Add(16 * time.Minute),
	})

	sp.flush()

	// Verify SQLite query planner uses entries_calico_thread_n partial index (zero full-table scan).
	cqSQL, cqArgs := entryCalicoRangeQuery(mainThread, 1, 100, 64)
	planRows, err := db.Query("EXPLAIN QUERY PLAN "+cqSQL, cqArgs...)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN calico range: %v", err)
	}
	var planLines []string
	for planRows.Next() {
		var id, parent, notused int
		var detail string
		if err := planRows.Scan(&id, &parent, &notused, &detail); err != nil {
			planRows.Close()
			t.Fatalf("scan calico plan: %v", err)
		}
		planLines = append(planLines, detail)
	}
	planRows.Close()
	planText := strings.Join(planLines, "\n")
	if !strings.Contains(planText, "entries_calico_thread_n") {
		t.Fatalf("expected EXPLAIN QUERY PLAN to use entries_calico_thread_n, got:\n%s", planText)
	}

	rec := call("GET", "/api/super/search?role=user&limit=20", nil)
	if rec.Code != 200 {
		t.Fatalf("GET /api/super/search?role=user = %d: %s", rec.Code, rec.Body.String())
	}
	var res SearchResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode: %v", err)
	}
	byID := map[string]SearchHit{}
	for _, h := range res.Results {
		byID[h.ID] = h
	}

	gotDirect := byID[uDirect.ID].ReplySnippet
	if !strings.Contains(gotDirect, "压测结论") || !strings.Contains(gotDirect, "P99 延迟 28ms") || !strings.Contains(gotDirect, "通过率 100%") || !strings.Contains(gotDirect, "perf_report.md") {
		t.Fatalf("direct re.entry reply_snippet unexpected: %q", gotDirect)
	}
	if strings.Contains(gotDirect, " …") {
		t.Fatalf("CJK reply_snippet under 120 runes must not be prematurely byte-clipped: %q", gotDirect)
	}
	for _, bad := range []string{"正在拉起", "受控回群", "###", "**", "```", "https://example.com", "/Users/alex/", "<svg"} {
		if strings.Contains(gotDirect, bad) {
			t.Fatalf("direct reply_snippet leaked %q: %q", bad, gotDirect)
		}
	}

	gotOrigin := byID[uOrigin.ID].ReplySnippet
	if gotOrigin != "常驻内存 42MB · 堆分配 12MB" {
		t.Fatalf("turn_origin metrics-only reply_snippet = %q, want %q", gotOrigin, "常驻内存 42MB · 堆分配 12MB")
	}
	if byID[uOrigin.ID].Topic != "内存排查" {
		t.Fatalf("user prompt without explicit topic should inherit matched reply topic, got %q", byID[uOrigin.ID].Topic)
	}

	gotSeq := byID[uSeq.ID].ReplySnippet
	if !strings.Contains(gotSeq, "可以，已把 最近提问 放在空态首组") {
		t.Fatalf("sequential reply_snippet unexpected: %q", gotSeq)
	}
	for _, bad := range []string{"[!NOTE]", "**", "```", "hidden code body", "好友来信", "额度已用尽", "Worker 汇报"} {
		if strings.Contains(gotSeq, bad) {
			t.Fatalf("sequential reply_snippet leaked %q: %q", bad, gotSeq)
		}
	}

	if got := byID[uCrossTopic.ID].ReplySnippet; got != "" {
		t.Fatalf("cross-topic prompt must not attach another topic's reply, got %q", got)
	}
	if got := byID[uSilent.ID].ReplySnippet; got != "" {
		t.Fatalf("silent-ack prompt must not attach unrelated reply, got %q", got)
	}
	if got := byID[uUnanswered.ID].ReplySnippet; got != "" {
		t.Fatalf("unanswered prompt must have empty reply_snippet, got %q", got)
	}

	// Verify pagination boundary: page 2 (limit=2, cursor from page 1) keeps exact reply matching
	// and never leaks page 1's reply onto page 2's top prompt (uCrossTopic).
	recP1 := call("GET", "/api/super/search?role=user&limit=2", nil)
	var p1 SearchResult
	if err := json.Unmarshal(recP1.Body.Bytes(), &p1); err != nil || !p1.HasMore || p1.NextCursor == "" {
		t.Fatalf("page 1 pagination failed: %+v err=%v", p1, err)
	}
	recP2 := call("GET", "/api/super/search?role=user&limit=2&cursor="+url.QueryEscape(p1.NextCursor), nil)
	var p2 SearchResult
	if err := json.Unmarshal(recP2.Body.Bytes(), &p2); err != nil {
		t.Fatalf("decode page 2: %v", err)
	}
	if len(p2.Results) != 2 || p2.Results[0].ID != uCrossTopic.ID || p2.Results[1].ID != uSeq.ID {
		t.Fatalf("unexpected page 2 order: %+v", p2.Results)
	}
	if p2.Results[0].ReplySnippet != "" {
		t.Fatalf("page 2 cross-topic item leaked reply_snippet: %q", p2.Results[0].ReplySnippet)
	}
	if !strings.Contains(p2.Results[1].ReplySnippet, "可以，已把 最近提问 放在空态首组") {
		t.Fatalf("page 2 sequential item lost reply_snippet: %q", p2.Results[1].ReplySnippet)
	}
}

func TestPendingAndTopicSummaryStripsCalloutMarkers(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "note callout on own line",
			in:   "> [!NOTE]\n已收敛为纯 GPU **transform / opacity** 合成层动画，消除了布局抖动。",
			want: "已收敛为纯 GPU transform / opacity 合成层动画，消除了布局抖动。",
		},
		{
			name: "warning callout with inline heading",
			in:   "> [!WARNING] 切换前核对连接上限\n保持超时配置不变。",
			want: "切换前核对连接上限 保持超时配置不变。",
		},
		{
			name: "bare callout tag",
			in:   "[!TIP] 快捷定位可直接按 Cmd+K",
			want: "快捷定位可直接按 Cmd+K",
		},
	}
	for _, tc := range cases {
		got := pendingSummary(tc.in, nil)
		if got != tc.want {
			t.Fatalf("%s: pendingSummary() = %q, want %q", tc.name, got, tc.want)
		}
		latest := &Entry{ID: "e2", Role: "calico", Text: tc.in}
		_, _, preview := topicSummaries("渲染优化", latest, nil, latest, latest)
		if preview != tc.want {
			t.Fatalf("%s: topicSummaries preview = %q, want %q", tc.name, preview, tc.want)
		}
	}
}

// An unnamed topic is called after the first line with words in it, or after the whole text when none has any.
func TestUnnamedTopicTitleSkipsLinesWithoutWords(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"> [!CAUTION]\n> /data00 空间已释放（100% → 39%，可用 173G），不过不是本 worker 执行的": "/data00 空间已释放（100% → 39%，可用 173G），不过不是本 worker…",
		"> [!NOTE] 磁盘快满了":               "磁盘快满了",
		"> [!TIP]\n>\n> 先看结论\n> 再看细节":   "先看结论",
		"[image:/tmp/a.png]\n截图里的按钮错位了": "截图里的按钮错位了",
		"> [!CAUTION]": "> [!CAUTION]",
	} {
		root := &Entry{ID: "e1", Role: "calico", Text: in}
		title, full, _ := topicSummaries("", root, nil, root, root)
		if title != want || full != pendingSummary(in, nil) {
			t.Errorf("topicSummaries(%q) = %q, %q, want title %q", in, title, full, want)
		}
	}
}
