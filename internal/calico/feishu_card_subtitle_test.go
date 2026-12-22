package calico

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	larkcallback "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func TestFeishuCardSubtitleSinglePriorityAndHierarchy(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		notice      notice
		wantTitle   string
		wantTpl     string
		wantSub     string
		wantHas     bool
		wantSummary string
	}{
		{
			name: "default card promotes topic to title and shows readable worker label in subtitle",
			notice: notice{
				topic:       "客户端优化",
				workerLabel: "飞书卡片副标题",
				re:          &Quote{Worker: "feat-card-sub", Who: "feat-card-sub", Text: "完成了基础改造"},
				text:        "全部单测已通过。",
			},
			wantTitle:   "客户端优化",
			wantTpl:     "default",
			wantSub:     "飞书卡片副标题",
			wantHas:     true,
			wantSummary: "全部单测已通过。",
		},
		{
			name: "actionable card merges topic and status in title and keeps distinct worker label in subtitle",
			notice: notice{
				topic:       "客户端优化",
				workerLabel: "飞书卡片副标题",
				options:     []string{"立即合入", "先观察"},
				text:        "是否立即合入主分支？",
			},
			wantTitle:   "客户端优化 · 需要你",
			wantTpl:     "orange",
			wantSub:     "飞书卡片副标题",
			wantHas:     true,
			wantSummary: "是否立即合入主分支？",
		},
		{
			name: "error card merges topic and status in title and shows readable English worker label in subtitle",
			notice: notice{
				topic:       "发布巡检",
				tone:        "error",
				workerLabel: "Release Notes",
				text:        "生成变更日志失败。",
			},
			wantTitle:   "发布巡检 · 出错了",
			wantTpl:     "red",
			wantSub:     "Release Notes",
			wantHas:     true,
			wantSummary: "生成变更日志失败。",
		},
		{
			name: "non-readable slug worker label omits subtitle instead of duplicating quote or body",
			notice: notice{
				topic:       "登录白屏排查",
				workerLabel: "feat-fix-login-01",
				re:          &Quote{Worker: "feat-fix-login-01", Who: "你", Text: "排查 Safari 下刷新令牌偶发 401。顺便看下缓存。"},
				text:        "已修复令牌刷新竞态。",
			},
			wantTitle:   "登录白屏排查",
			wantTpl:     "default",
			wantSub:     "",
			wantHas:     false,
			wantSummary: "已修复令牌刷新竞态。",
		},
		{
			name: "worker label equal to worker name omits subtitle instead of duplicating quote or body",
			notice: notice{
				topic:       "缓存优化",
				workerLabel: "Release",
				re:          &Quote{Worker: "Release", Who: "Release", Text: "命中率已提升到 94%。"},
				text:        "巡检完成。",
			},
			wantTitle:   "缓存优化",
			wantTpl:     "default",
			wantSub:     "",
			wantHas:     false,
			wantSummary: "巡检完成。",
		},
		{
			name: "short plain message with topic omits subtitle so body is never repeated",
			notice: notice{
				topic: "库存口径统计",
				text:  "完整漏斗汇总已经同步进群了。",
			},
			wantTitle:   "库存口径统计",
			wantTpl:     "default",
			wantSub:     "",
			wantHas:     false,
			wantSummary: "完整漏斗汇总已经同步进群了。",
		},
		{
			name: "long plain message with topic omits subtitle while keeping clipped summary preview",
			notice: notice{
				topic: "钉住与小本本布局",
				text:  "本波 4 项修复（抽屉展开、独立进程域防连坐、重启防重复路由、操作栏留白）已全部合入并热替上线（`dev-7869507`），服务配置已切为 `KillMode=process`，以后热替再也不会打断在跑任务了！",
			},
			wantTitle:   "钉住与小本本布局",
			wantTpl:     "default",
			wantSub:     "",
			wantHas:     false,
			wantSummary: clip("本波 4 项修复（抽屉展开、独立进程域防连坐、重启防重复路由、操作栏留白）已全部合入并热替上线（dev-7869507），服务配置已切为 KillMode=process，以后热替再也不会打断在跑任务了！", 60),
		},
		{
			name: "quoted reply without readable worker label omits subtitle so inline quote is never repeated",
			notice: notice{
				topic: "版本发版",
				re:    &Quote{Who: "你", Text: "帮我检查这批发布说明是否完整"},
				text:  "已完成全量回归测试，共 42 个用例全部通过。下一步准备打标签。",
			},
			wantTitle:   "版本发版",
			wantTpl:     "default",
			wantSub:     "",
			wantHas:     false,
			wantSummary: clip("已完成全量回归测试，共 42 个用例全部通过。下一步准备打标签。", 60),
		},
		{
			name: "blocked card without worker label keeps topic and status in title and omits subtitle",
			notice: notice{
				topic: "构建优化",
				tone:  "blocked",
				re:    &Quote{Worker: "wk-build", Who: "wk-build", Text: "等你确认"},
				text:  "是否跳过慢速集成测试直接打包？",
			},
			wantTitle:   "构建优化 · 需要你",
			wantTpl:     "orange",
			wantSub:     "",
			wantHas:     false,
			wantSummary: "是否跳过慢速集成测试直接打包？",
		},
		{
			name: "picked option quote without worker label omits subtitle",
			notice: notice{
				topic: "灰度发布",
				re:    &Quote{Who: "你选择了", Text: "「切 10% 流量」"},
				text:  "已开始执行灰度放量。",
			},
			wantTitle:   "灰度发布",
			wantTpl:     "default",
			wantSub:     "",
			wantHas:     false,
			wantSummary: "已开始执行灰度放量。",
		},
		{
			name: "worker label duplicating topic prefix strips topic prefix cleanly",
			notice: notice{
				topic:       "版本发版评审",
				workerLabel: "版本发版评审：核心链路压测",
				text:        "压测结果全部达标，详情见附表。",
			},
			wantTitle:   "版本发版评审",
			wantTpl:     "default",
			wantSub:     "核心链路压测",
			wantHas:     true,
			wantSummary: "压测结果全部达标，详情见附表。",
		},
		{
			name: "worker label duplicating topic exactly omits redundant subtitle",
			notice: notice{
				topic:       "版本发版评审",
				workerLabel: "版本发版评审",
				text:        "核心链路压测已达标。",
			},
			wantTitle:   "版本发版评审",
			wantTpl:     "default",
			wantSub:     "",
			wantHas:     false,
			wantSummary: "核心链路压测已达标。",
		},
		{
			name: "worker label duplicating body exact text or opening prefix omits subtitle",
			notice: notice{
				topic:       "通知体验优化",
				workerLabel: "飞书卡片副标题",
				text:        "**飞书卡片副标题**：已修复并合入主分支。",
			},
			wantTitle:   "通知体验优化",
			wantTpl:     "default",
			wantSub:     "",
			wantHas:     false,
			wantSummary: "飞书卡片副标题：已修复并合入主分支。",
		},
		{
			name: "worker label duplicating inline quote prefix omits subtitle",
			notice: notice{
				topic:       "通知体验优化",
				workerLabel: "修分页单测",
				re:          &Quote{Worker: "wk-page", Who: "wk-page", Text: "修分页单测已完成"},
				text:        "已合并。",
			},
			wantTitle:   "通知体验优化",
			wantTpl:     "default",
			wantSub:     "",
			wantHas:     false,
			wantSummary: "已合并。",
		},
		{
			name: "ASCII worker label preserves word boundary check against longer body word",
			notice: notice{
				topic:       "CI 流水线",
				workerLabel: "Build",
				text:        "Building release artifacts completed.",
			},
			wantTitle:   "CI 流水线",
			wantTpl:     "default",
			wantSub:     "Build",
			wantHas:     true,
			wantSummary: "Building release artifacts completed.",
		},
		{
			name: "ASCII worker label matching body opening phrase omits subtitle",
			notice: notice{
				topic:       "CI 流水线",
				workerLabel: "Release Notes",
				text:        "Release Notes generation failed.",
			},
			wantTitle:   "CI 流水线",
			wantTpl:     "default",
			wantSub:     "",
			wantHas:     false,
			wantSummary: "Release Notes generation failed.",
		},
		{
			name: "untagged default card falls back to Calico title and shows readable worker label directly",
			notice: notice{
				workerLabel: "修分页单测",
				text:        "分页边界用例全部修复。",
			},
			wantTitle:   "Calico",
			wantTpl:     "default",
			wantSub:     "修分页单测",
			wantHas:     true,
			wantSummary: "分页边界用例全部修复。",
		},
		{
			name: "untagged decision card without worker label falls back to 需要你 and omits subtitle",
			notice: notice{
				options: []string{"继续", "终止"},
				re:      &Quote{Who: "你", Text: "检查连接池配置"},
				text:    "发现连接数偏低，是否调大上限？",
			},
			wantTitle:   "需要你",
			wantTpl:     "orange",
			wantSub:     "",
			wantHas:     false,
			wantSummary: "发现连接数偏低，是否调大上限？",
		},
		{
			name: "untagged notice with only internal path and ID omits subtitle cleanly",
			notice: notice{
				text: "#t24345 /Users/dev/project/internal/app/main.go",
			},
			wantTitle:   "Calico",
			wantTpl:     "default",
			wantSub:     "",
			wantHas:     false,
			wantSummary: "t24345 /Users/dev/project/internal/app/main.go",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			doc := parseCardDoc(t, larkCard([]notice{tc.notice}, ""))
			gotTit, gotTpl := cardHeaderTitle(t, doc)
			if gotTit != tc.wantTitle || gotTpl != tc.wantTpl {
				t.Fatalf("header = (%q, %q), want (%q, %q)", gotTit, gotTpl, tc.wantTitle, tc.wantTpl)
			}
			gotSub, gotHas := cardHeaderSubtitle(doc)
			if gotHas != tc.wantHas || gotSub != tc.wantSub {
				t.Fatalf("subtitle = (%q, %v), want (%q, %v)", gotSub, gotHas, tc.wantSub, tc.wantHas)
			}
			if doc.Config.Summary.Content != tc.wantSummary {
				t.Fatalf("config.summary.content = %q, want %q", doc.Config.Summary.Content, tc.wantSummary)
			}
		})
	}
}

func TestFeishuEntryCardNoBodyDuplicateSubtitleShortAndLong(t *testing.T) {
	t.Parallel()

	const ownerID = "ou_card_dup_check"
	const link = "http://127.0.0.1:7788/#/calico"

	shortBody := "完整漏斗汇总已经同步进群了。"
	longBody := "本波 4 项修复（抽屉展开、独立进程域防连坐、重启防重复路由、操作栏留白）已全部合入并热替上线（`dev-7869507`），服务配置已切为 `KillMode=process`，以后热替再也不会打断在跑任务了！刷新页面即可体验。"

	cases := []struct {
		name        string
		entry       Entry
		resolved    string
		wantTitle   string
		wantTpl     string
		wantSub     string
		wantHasSub  bool
		wantMention bool
		wantSummary string
	}{
		{
			name:        "short tagged normal card omits subtitle and preserves summary",
			entry:       Entry{ID: "e_short_1", Topic: "库存口径统计", Text: shortBody},
			wantTitle:   "库存口径统计",
			wantTpl:     "default",
			wantHasSub:  false,
			wantSummary: shortBody,
		},
		{
			name:        "short untagged normal card omits subtitle and preserves summary",
			entry:       Entry{ID: "e_short_2", Text: shortBody},
			wantTitle:   "Calico",
			wantTpl:     "default",
			wantHasSub:  false,
			wantSummary: shortBody,
		},
		{
			name:        "long tagged normal card omits subtitle and clips summary cleanly",
			entry:       Entry{ID: "e_long_1", Topic: "钉住与小本本布局", Text: longBody},
			wantTitle:   "钉住与小本本布局",
			wantTpl:     "default",
			wantHasSub:  false,
			wantSummary: clip("本波 4 项修复（抽屉展开、独立进程域防连坐、重启防重复路由、操作栏留白）已全部合入并热替上线（dev-7869507），服务配置已切为 KillMode=process，以后热替再也不会打断在跑任务了！刷新页面即可体验。", 60),
		},
		{
			name:        "long decision card preserves @mention and summary without repeating body in subtitle",
			entry:       Entry{ID: "e_long_opt", Topic: "灰度放量", Text: longBody, Options: []string{"继续放量", "先观望"}},
			wantTitle:   "灰度放量 · 需要你",
			wantTpl:     "orange",
			wantHasSub:  false,
			wantMention: true,
			wantSummary: clip("本波 4 项修复（抽屉展开、独立进程域防连坐、重启防重复路由、操作栏留白）已全部合入并热替上线（dev-7869507），服务配置已切为 KillMode=process，以后热替再也不会打断在跑任务了！刷新页面即可体验。", 60),
		},
		{
			name:        "short todo card preserves @mention and summary without repeating body in subtitle",
			entry:       Entry{ID: "e_short_chk", Topic: "发版核对", Text: "请核对变更日志是否准确。", Check: true},
			wantTitle:   "发版核对 · 需要你",
			wantTpl:     "orange",
			wantHasSub:  false,
			wantMention: true,
			wantSummary: "请核对变更日志是否准确。",
		},
		{
			name:        "short error card preserves @mention and summary without repeating body in subtitle",
			entry:       Entry{ID: "e_short_err", Topic: "发布巡检", Text: "校验发布包失败。", Tone: "error"},
			wantTitle:   "发布巡检 · 出错了",
			wantTpl:     "red",
			wantHasSub:  false,
			wantMention: true,
			wantSummary: "校验发布包失败。",
		},
		{
			name:        "worker card with distinct label keeps label in subtitle alongside clean summary",
			entry:       Entry{ID: "e_wk_1", Topic: "客户端优化", Text: shortBody, feishuWorkerLabel: "数据看板重构"},
			wantTitle:   "客户端优化",
			wantTpl:     "default",
			wantSub:     "数据看板重构",
			wantHasSub:  true,
			wantSummary: shortBody,
		},
		{
			name:        "resolved decision card removes @mention and omits body-duplicate subtitle",
			entry:       Entry{ID: "e_res_opt", Topic: "灰度放量", Text: "是否切 10% 流量？", Options: []string{"切 10%", "暂缓"}},
			resolved:    "已选择：切 10%",
			wantTitle:   "灰度放量 · 已处理",
			wantTpl:     "grey",
			wantHasSub:  false,
			wantMention: false,
			wantSummary: "是否切 10% 流量？",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw, err := marshalCardJSON(buildFeishuEntryCardWithMention(&tc.entry, link, tc.resolved, ownerID))
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			doc := parseCardDoc(t, raw)
			gotTit, gotTpl := cardHeaderTitle(t, doc)
			if gotTit != tc.wantTitle || gotTpl != tc.wantTpl {
				t.Fatalf("header = (%q, %q), want (%q, %q)", gotTit, gotTpl, tc.wantTitle, tc.wantTpl)
			}
			gotSub, hasSub := cardHeaderSubtitle(doc)
			if hasSub != tc.wantHasSub || gotSub != tc.wantSub {
				t.Fatalf("subtitle = (%q, %v), want (%q, %v)", gotSub, hasSub, tc.wantSub, tc.wantHasSub)
			}
			if doc.Config.Summary.Content != tc.wantSummary {
				t.Fatalf("config.summary.content = %q, want %q", doc.Config.Summary.Content, tc.wantSummary)
			}
			if strings.Contains(doc.Config.Summary.Content, "<at") {
				t.Fatalf("config.summary.content must not contain <at>: %q", doc.Config.Summary.Content)
			}
			hasAt := strings.Contains(raw, "<at id="+ownerID+"></at>")
			if hasAt != tc.wantMention {
				t.Fatalf("hasMention = %v, want %v\n%s", hasAt, tc.wantMention, raw)
			}
			bodyContent, _ := doc.Body.Elements[0]["content"].(string)
			if !strings.Contains(bodyContent, sanitizeFeishuCardText(tc.entry.Text)) {
				t.Fatalf("body missing full entry text: got %q", bodyContent)
			}
			// Verify the body text appears strictly once across the entire card JSON when subtitle is omitted.
			if !tc.wantHasSub && len([]rune(tc.entry.Text)) <= 30 {
				if cnt := strings.Count(raw, tc.entry.Text); cnt > 2 {
					// At most 2 occurrences: config.summary.content + body.elements[0].content.
					t.Fatalf("short message appeared %d times in card JSON (expected <=2: summary + body):\n%s", cnt, raw)
				}
			}
		})
	}
}

func TestFeishuCardSubtitleBatchSummaries(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		ns        []notice
		wantTitle string
		wantTpl   string
		wantSub   string
	}{
		{
			name: "default same-topic batch puts topic in title and progress count in subtitle",
			ns: []notice{
				{topic: "发布巡检", text: "前端构建完成"},
				{topic: "发布巡检", text: "后端镜像已推送"},
				{topic: "发布巡检", text: "冒烟验证通过"},
			},
			wantTitle: "发布巡检",
			wantTpl:   "default",
			wantSub:   "3 条进展",
		},
		{
			name: "default multi-topic batch joins short topics in title and shows progress count in subtitle",
			ns: []notice{
				{topic: "发版上线", text: "前端构建完成"},
				{topic: "数据库迁移", text: "索引预热完成"},
			},
			wantTitle: "发版上线 · 数据库迁移",
			wantTpl:   "default",
			wantSub:   "2 条进展",
		},
		{
			name: "default three-topic batch summarizes topics concisely in title",
			ns: []notice{
				{topic: "发版上线", text: "步骤一完成"},
				{topic: "数据库迁移", text: "步骤二完成"},
				{topic: "监控告警", text: "步骤三完成"},
			},
			wantTitle: "发版上线 · 数据库迁移 等 3 个话题",
			wantTpl:   "default",
			wantSub:   "3 条进展",
		},
		{
			name: "default single-topic plus untagged batch adds etc marker in title",
			ns: []notice{
				{topic: "发布巡检", text: "步骤一完成"},
				{text: "顺带一条提醒"},
			},
			wantTitle: "发布巡检 等",
			wantTpl:   "default",
			wantSub:   "2 条进展",
		},
		{
			name: "default untagged batch falls back to Calico title and progress count subtitle",
			ns: []notice{
				{text: "任务一完成"},
				{text: "任务二完成"},
			},
			wantTitle: "Calico",
			wantTpl:   "default",
			wantSub:   "2 条进展",
		},
		{
			name: "actionable same-topic batch puts topic and status in title and pending decisions count in subtitle",
			ns: []notice{
				{topic: "灰度发布", options: []string{"切 10%", "暂缓"}, text: "是否切 10%？"},
				{topic: "灰度发布", check: true, text: "请核对回滚预案"},
			},
			wantTitle: "灰度发布 · 需要你",
			wantTpl:   "orange",
			wantSub:   "待你拍板（2 项）",
		},
		{
			name: "actionable untagged batch falls back to 需要你 and shows pending decisions count directly",
			ns: []notice{
				{options: []string{"A", "B"}, text: "选哪个？"},
				{tone: "blocked", text: "等待授权"},
			},
			wantTitle: "需要你",
			wantTpl:   "orange",
			wantSub:   "待你拍板（2 项）",
		},
		{
			name: "actionable three-topic batch keeps compact multi-topic summary in title and decision count in subtitle",
			ns: []notice{
				{topic: "登录白屏排查", check: true, text: "请确认现象"},
				{topic: "灰度发布", options: []string{"切流", "回滚"}, text: "是否切流？"},
				{topic: "数据库迁移", text: "预检完成"},
			},
			wantTitle: "登录白屏排查等 3 个话题 · 需要你",
			wantTpl:   "orange",
			wantSub:   "待你拍板（2 项）",
		},
		{
			name: "error multi-topic batch puts topics and status in title and error count in subtitle",
			ns: []notice{
				{topic: "支付回调", tone: "error", text: "超时报错"},
				{topic: "库存同步", tone: "error", text: "校验失败"},
			},
			wantTitle: "支付回调、库存同步 · 出错了",
			wantTpl:   "red",
			wantSub:   "出错（2 项）",
		},
		{
			name: "error untagged batch falls back to 出错了 and shows error count directly",
			ns: []notice{
				{tone: "error", text: "构建失败"},
				{text: "日志已归档"},
			},
			wantTitle: "出错了",
			wantTpl:   "red",
			wantSub:   "出错（1 项）",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			doc := parseCardDoc(t, larkCard(tc.ns, ""))
			gotTit, gotTpl := cardHeaderTitle(t, doc)
			if gotTit != tc.wantTitle || gotTpl != tc.wantTpl {
				t.Fatalf("header = (%q, %q), want (%q, %q)", gotTit, gotTpl, tc.wantTitle, tc.wantTpl)
			}
			gotSub, has := cardHeaderSubtitle(doc)
			if !has || gotSub != tc.wantSub {
				t.Fatalf("subtitle = (%q, %v), want (%q, true)", gotSub, has, tc.wantSub)
			}
			if utf8.RuneCountInString(gotTit) > feishuCardTopicMaxRunes {
				t.Fatalf("title exceeds max runes (%d > %d): %q", utf8.RuneCountInString(gotTit), feishuCardTopicMaxRunes, gotTit)
			}
			if utf8.RuneCountInString(gotSub) > feishuCardSubtitleMaxRunes {
				t.Fatalf("subtitle exceeds max runes (%d > %d): %q", utf8.RuneCountInString(gotSub), feishuCardSubtitleMaxRunes, gotSub)
			}
		})
	}
}

func TestFeishuCardSubtitleMarkdownSanitizeNoiseAndClip(t *testing.T) {
	t.Parallel()

	t.Run("sanitizes Markdown, mentions, IPv6, IDs and control characters on readable worker labels", func(t *testing.T) {
		cases := []struct {
			name    string
			notice  notice
			wantSub string
			wantHas bool
			forbid  []string
		}{
			{
				name: "markdown formatting, link label and mention on worker label",
				notice: notice{
					topic:       "发布说明",
					workerLabel: "<at id=ou_user_12345></at> **重点**：同步 [手册](https://example.com/docs/v2) 修 `sub_max` _截断_ ~~旧版~~",
					text:        "后续观察指标。",
				},
				wantHas: false, // contains bare URL so rejected by isReadableWorkerLabel
			},
			{
				name: "markdown inline formatting on readable worker label",
				notice: notice{
					topic:       "发布说明",
					workerLabel: "**重点**：修 `sub_max` _截断_ ~~旧版~~",
					text:        "后续观察指标。",
				},
				wantSub: "重点：修 sub_max 截断 旧版",
				wantHas: true,
				forbid:  []string{"**", "~~", "`"},
			},
			{
				name: "strips commit SHA and open_id from readable worker label",
				notice: notice{
					topic:       "稳定性治理",
					tone:        "error",
					workerLabel: "节点超时排查（commit c14b9b5，ou_abc123456）",
					text:        "定位到回调连接池超时。",
				},
				wantSub: "节点超时排查",
				wantHas: true,
				forbid:  []string{"c14b9b5", "ou_abc123456"},
			},
			{
				name: "preserves dates, ratios, versions and e2e wording in worker label",
				notice: notice{
					workerLabel: "A/B 10/12 组 2026/12/03 过 v0.3.24 e2e",
					text:        "验收完成。",
				},
				wantSub: "A/B 10/12 组 2026/12/03 过 v0.3.24 e2e",
				wantHas: true,
			},
			{
				name: "strips control characters and collapses multi-line worker label to single line",
				notice: notice{
					topic:       "告警收敛",
					workerLabel: "排查\t队列\x00延迟\r\n专项",
					text:        "处理完毕。",
				},
				wantSub: "排查 队列延迟 专项",
				wantHas: true,
				forbid:  []string{"\n", "\r", "\t", "\x00"},
			},
			{
				name: "worker label carrying file path or trigger hash is rejected cleanly",
				notice: notice{
					topic:       "稳定性治理",
					workerLabel: "[#t24345] 修 internal/calico/lark.go",
					text:        "已提交修复。",
				},
				wantHas: false,
			},
		}

		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				doc := parseCardDoc(t, larkCard([]notice{tc.notice}, ""))
				gotSub, has := cardHeaderSubtitle(doc)
				if has != tc.wantHas {
					t.Fatalf("subtitle presence = (%q, %v), want %v", gotSub, has, tc.wantHas)
				}
				if !tc.wantHas {
					return
				}
				if gotSub != tc.wantSub {
					t.Fatalf("subtitle = %q, want %q", gotSub, tc.wantSub)
				}
				for _, bad := range tc.forbid {
					if strings.Contains(gotSub, bad) {
						t.Fatalf("subtitle %q leaked forbidden token %q", gotSub, bad)
					}
				}
				if strings.ContainsAny(gotSub, "\r\n\t\x00") {
					t.Fatalf("subtitle must be single-line clean: %q", gotSub)
				}
			})
		}
	})

	t.Run("long worker label and long topic stay bounded within rune limit with ellipsis", func(t *testing.T) {
		longLabel := strings.Repeat("排查线上回调连接池耗尽问题", 5)
		docSingle := parseCardDoc(t, larkCard([]notice{{topic: "稳定性专项", workerLabel: longLabel, tone: "blocked", text: "等待确认方案。"}}, ""))
		if titSingle, tpl := cardHeaderTitle(t, docSingle); titSingle != "稳定性专项 · 需要你" || tpl != "orange" {
			t.Fatalf("long single header = (%q, %q), want (稳定性专项 · 需要你, orange)", titSingle, tpl)
		}
		subSingle, has := cardHeaderSubtitle(docSingle)
		if !has {
			t.Fatal("expected single worker label subtitle")
		}
		if !utf8.ValidString(subSingle) || utf8.RuneCountInString(subSingle) > feishuCardSubtitleMaxRunes || !strings.HasSuffix(subSingle, "…") {
			t.Fatalf("long single subtitle invalid: runes=%d got=%q", utf8.RuneCountInString(subSingle), subSingle)
		}
		if strings.HasPrefix(subSingle, "稳定性专项 · ") {
			t.Fatalf("long single subtitle must not repeat topic prefix: %q", subSingle)
		}

		// Extremely long topic without workerLabel clips the topic in title while preserving " · 需要你", omitting subtitle, and keeping config.summary.
		longTopic := strings.Repeat("超长话题治理专项名称", 4)
		docLongTopic := parseCardDoc(t, larkCard([]notice{{topic: longTopic, tone: "blocked", text: "是否立即回滚灰度版本？"}}, ""))
		titLongTopic, tplLongTopic := cardHeaderTitle(t, docLongTopic)
		if tplLongTopic != "orange" || !utf8.ValidString(titLongTopic) || utf8.RuneCountInString(titLongTopic) > feishuCardTopicMaxRunes || !strings.HasSuffix(titLongTopic, " · 需要你") {
			t.Fatalf("long topic title invalid: runes=%d got=(%q, %q)", utf8.RuneCountInString(titLongTopic), titLongTopic, tplLongTopic)
		}
		if subLongTopic, has := cardHeaderSubtitle(docLongTopic); has {
			t.Fatalf("long topic subtitle = (%q, %v), want omitted", subLongTopic, has)
		}
		if docLongTopic.Config.Summary.Content != "是否立即回滚灰度版本？" {
			t.Fatalf("long topic summary = %q, want 是否立即回滚灰度版本？", docLongTopic.Config.Summary.Content)
		}

		// Long topic batch clips topic in title while preserving trailing status suffix and clean decision count in subtitle.
		docLongBatch := parseCardDoc(t, larkCard([]notice{
			{topic: longTopic, options: []string{"A", "B"}, text: "第一项"},
			{topic: longTopic, check: true, text: "第二项"},
		}, ""))
		titLongBatch, tplLongBatch := cardHeaderTitle(t, docLongBatch)
		if tplLongBatch != "orange" || !utf8.ValidString(titLongBatch) || utf8.RuneCountInString(titLongBatch) > feishuCardTopicMaxRunes || !strings.HasSuffix(titLongBatch, " · 需要你") {
			t.Fatalf("long batch title invalid: runes=%d got=(%q, %q)", utf8.RuneCountInString(titLongBatch), titLongBatch, tplLongBatch)
		}
		subLongBatch, has := cardHeaderSubtitle(docLongBatch)
		if !has || subLongBatch != "待你拍板（2 项）" {
			t.Fatalf("long batch subtitle = (%q, %v), want (待你拍板（2 项）, true)", subLongBatch, has)
		}
	})
}

func TestFeishuCardSubtitleWorkerLabelIntegration(t *testing.T) {
	t.Parallel()
	_, sp, fa, ff, sink := setupFeishuTestHarness(t)
	ctx := context.Background()

	ownerID := "ou_allowed_owner"
	fa.mu.Lock()
	fa.lastInbound = feishuRoute{chatID: "oc_p2p_sub", chatType: "p2p", openID: ownerID, at: time.Now()}
	fa.lastP2P = fa.lastInbound
	fa.mu.Unlock()

	sp.mu.Lock()
	sp.st.Workers["wk-sub-zh"] = &Worker{
		Name:   "wk-sub-zh",
		Label:  "飞书卡片副标题",
		Thread: mainThread,
		Kind:   "claude",
		Status: "done",
		Topic:  "通知体验优化",
	}
	sp.mu.Unlock()

	// 1) Normal worker report reply: default card puts topic in title and readable worker label in subtitle.
	if err := sp.Report("wk-sub-zh", "完成了卡片头部升级并补齐单测。"); err != nil {
		t.Fatalf("Report: %v", err)
	}
	sp.mu.Lock()
	trigID := sp.st.Triggers[len(sp.st.Triggers)-1].ID
	sp.mu.Unlock()

	rep, _ := sp.ReplyWithTopic(mainThread, "已完成改造，请验收。", "#"+trigID, nil, false, nil, SourceMeta{}, false, "")
	if rep.Topic != "" {
		t.Fatalf("must not mutate stored Entry.Topic, got %q", rep.Topic)
	}
	repCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), "已完成改造，请验收。")
	})
	repDoc := parseCardDoc(t, extractCardContent(repCall.Body))
	if tit, tpl := cardHeaderTitle(t, repDoc); tit != "通知体验优化" || tpl != "default" {
		t.Fatalf("worker normal reply header = (%q, %q), want (通知体验优化, default)", tit, tpl)
	}
	if sub, has := cardHeaderSubtitle(repDoc); !has || sub != "飞书卡片副标题" {
		t.Fatalf("worker normal reply subtitle = (%q, %v), want (飞书卡片副标题, true)", sub, has)
	}

	// 2) Interactive decision reply referencing the same worker keeps "话题 · 需要你/已处理" in title and worker label in subtitle across push, callback, and PATCH.
	optEntry, _ := sp.ReplyWithTopic(mainThread, "是否顺手合入主分支？", "#"+trigID, []string{"合入", "暂缓"}, false, nil, SourceMeta{}, false, "")
	optCall := ff.waitForCall(t, func(c fakeFeishuCall) bool {
		return c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/messages" && strings.Contains(extractCardContent(c.Body), optEntry.ID)
	})
	optDoc := parseCardDoc(t, extractCardContent(optCall.Body))
	if tit, tpl := cardHeaderTitle(t, optDoc); tit != "通知体验优化 · 需要你" || tpl != "orange" {
		t.Fatalf("worker decision header = (%q, %q), want (通知体验优化 · 需要你, orange)", tit, tpl)
	}
	if sub, has := cardHeaderSubtitle(optDoc); !has || sub != "飞书卡片副标题" {
		t.Fatalf("worker decision subtitle = (%q, %v), want (飞书卡片副标题, true)", sub, has)
	}

	pickResp, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
		EventV2Base: &larkevent.EventV2Base{Header: &larkevent.EventHeader{EventID: "evt_wk_sub_pick"}},
		Event: &larkcallback.CardActionTriggerRequest{
			Operator: &larkcallback.Operator{OpenID: ownerID},
			Context:  &larkcallback.Context{OpenChatID: "oc_p2p_sub", OpenMessageID: "om_wk_sub_1"},
			Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "pick_opt", "entry_id": optEntry.ID, "opt_idx": "0"}},
		},
	}, sink)
	if err != nil || pickResp == nil || pickResp.Card == nil {
		t.Fatalf("handleCardAction pick_opt: resp=%+v err=%v", pickResp, err)
	}
	pickRaw, err := marshalCardJSON(pickResp.Card.Data.(map[string]any))
	if err != nil {
		t.Fatalf("marshal pick card: %v", err)
	}
	pickDoc := parseCardDoc(t, pickRaw)
	if tit, tpl := cardHeaderTitle(t, pickDoc); tit != "通知体验优化 · 已处理" || tpl != "grey" {
		t.Fatalf("picked worker decision header = (%q, %q), want (通知体验优化 · 已处理, grey)", tit, tpl)
	}
	if sub, has := cardHeaderSubtitle(pickDoc); !has || sub != "飞书卡片副标题" {
		t.Fatalf("picked worker decision subtitle = (%q, %v), want (飞书卡片副标题, true)", sub, has)
	}

	// 3) Direct worker blocked event queued into notifyBuf carries workerLabel into away larkCard.
	sp.mu.Lock()
	sp.notifyBuf = nil
	blk := sp.addEntryLocked("event", mainThread, "wk-sub-zh 等你确认", "wk-sub-zh", "blocked")
	bufSnap := append([]notice(nil), sp.notifyBuf...)
	sp.mu.Unlock()
	if len(bufSnap) != 1 || bufSnap[0].entryID != blk.ID || bufSnap[0].workerLabel != "飞书卡片副标题" {
		t.Fatalf("notifyBuf worker event = %+v, want workerLabel=飞书卡片副标题", bufSnap)
	}
	blkDoc := parseCardDoc(t, larkCard(bufSnap, ""))
	if tit, tpl := cardHeaderTitle(t, blkDoc); tit != "通知体验优化 · 需要你" || tpl != "orange" {
		t.Fatalf("worker blocked card header = (%q, %q), want (通知体验优化 · 需要你, orange)", tit, tpl)
	}
	if sub, has := cardHeaderSubtitle(blkDoc); !has || sub != "飞书卡片副标题" {
		t.Fatalf("worker blocked card subtitle = (%q, %v), want (飞书卡片副标题, true)", sub, has)
	}
}
