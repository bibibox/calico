package calico

import (
	"encoding/json"
	"strings"
	"testing"
)

// NOTE: all IPv6 literals below use the RFC 3849 documentation prefix
// (2001:db8::/32); never paste real peer addresses or machine labels into
// committed tests — the production leak this guards against was a real
// internal address seen in a private screenshot.

func TestSanitizeFeishuCardText(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		in      string
		want    string
		notWant []string
	}{
		{
			name: "peer request shaped like the reported card with bracketed IPv6 URL",
			in:   "测试边牧（http://[2001:db8:1234:5678::abcd]:8443）发来好狗友申请，点此审批",
			want: "测试边牧发来好狗友申请，点此审批",
			notWant: []string{
				"2001:db8", "[2001", ":8443", "http://[", "1234:5678", "abcd",
			},
		},
		{
			name:    "ipv6 url with path and query collapses surrounding spaces",
			in:      "see http://[2001:db8::1]:8443/path?x=1 now",
			want:    "see now",
			notWant: []string{"2001:db8", "[2001", ":8443"},
		},
		{
			name:    "bare bracketed ipv6 host with port without scheme",
			in:      "addr [2001:db8:1234:5678::abcd]:8443 end",
			want:    "addr end",
			notWant: []string{"2001:db8", ":8443", "1234:5678"},
		},
		{
			name:    "ipv6 zone id",
			in:      "link http://[fe80::1%25eth0]:8443/ ok",
			want:    "link ok",
			notWant: []string{"fe80", "eth0", ":8443"},
		},
		{
			name: "plain chinese notification untouched",
			in:   "收到 1 条狗友申请，通过后即可双向协作",
			want: "收到 1 条狗友申请，通过后即可双向协作",
		},
		{
			name: "markdown link to public site untouched",
			in:   "[项目文档](https://docs.example.com/calico/) 欢迎查看",
			want: "[项目文档](https://docs.example.com/calico/) 欢迎查看",
		},
		{
			name: "ipv4 url untouched",
			in:   "打开 http://127.0.0.1:18080 审批",
			want: "打开 http://127.0.0.1:18080 审批",
		},
		{
			name: "empty full-width wrapper tidied",
			in:   "测试边牧（）发来申请",
			want: "测试边牧发来申请",
		},
		{
			name: "ordinary bracketed note without colon kept",
			in:   "见 [abcd] 备注即可",
			want: "见 [abcd] 备注即可",
		},
		{
			name: "empty string",
			in:   "",
			want: "",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := sanitizeFeishuCardText(tc.in)
			if got != tc.want {
				t.Fatalf("sanitizeFeishuCardText(%q) = %q, want %q", tc.in, got, tc.want)
			}
			for _, bad := range tc.notWant {
				if strings.Contains(got, bad) {
					t.Fatalf("sanitized text %q still contains leaked fragment %q", got, bad)
				}
			}
		})
	}
}

// TestFeishuPeerRequestCardHasNoBareIPv6 renders a peer-request event with
// the same shape as the reported production card through both card builders
// and asserts the long IPv6 endpoint never reaches the card JSON (body or
// summary).
func TestFeishuPeerRequestCardHasNoBareIPv6(t *testing.T) {
	t.Parallel()

	peerText := "测试边牧（http://[2001:db8:1234:5678::abcd]:8443）发来好狗友申请，点此审批"
	leakFragments := []string{"2001:db8", "[2001", ":8443", "http://[", "1234:5678", "abcd"}

	assertCardClean := func(t *testing.T, raw string) {
		t.Helper()
		for _, bad := range leakFragments {
			if strings.Contains(raw, bad) {
				t.Fatalf("card JSON leaks IPv6 fragment %q:\n%s", bad, raw)
			}
		}
		if !strings.Contains(raw, "测试边牧") {
			t.Fatalf("card lost the pal nickname:\n%s", raw)
		}
		if !strings.Contains(raw, "发来好狗友申请") {
			t.Fatalf("card lost the request wording:\n%s", raw)
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			t.Fatalf("card JSON invalid: %v\n%s", err, raw)
		}
		cfg, _ := doc["config"].(map[string]any)
		summary, _ := cfg["summary"].(map[string]any)["content"].(string)
		for _, bad := range leakFragments {
			if strings.Contains(summary, bad) {
				t.Fatalf("card summary leaks IPv6 fragment %q: %q", bad, summary)
			}
		}
	}

	// Single-entry Schema 2.0 card (the peer approval card path).
	entry := &Entry{ID: "e_peer_req_ipv6", Text: peerText, Tone: "blocked"}
	card := buildFeishuEntryCardWithMention(entry, "http://127.0.0.1:18080/?t=test-token", "", "")
	rawEntry, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	assertCardClean(t, string(rawEntry))

	// Batch / notices card path (larkCard + optional mention prepend).
	ns := []notice{{tone: "blocked", text: peerText}}
	rawNotices := buildFeishuNoticesCard(ns, "http://127.0.0.1:18080", "")
	assertCardClean(t, rawNotices)

	// The plain builder wrapper used elsewhere shares the same sanitization.
	rawPlain, err := json.Marshal(buildFeishuEntryCard(entry, "http://127.0.0.1:18080", ""))
	if err != nil {
		t.Fatal(err)
	}
	assertCardClean(t, string(rawPlain))
}

func TestSanitizeFeishuCardRichTextDowngrade(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		in      string
		want    []string
		notWant []string
	}{
		{
			name: "fenced metrics block converts to KPI list with semantic delta colors",
			in: strings.Join([]string{
				"```metrics",
				"通过率 | 100% | +2%",
				"P99 延迟 | 42 ms | -18.4%",
				"错误率 | 0 ERROR | 18h clean",
				"- Build Time: 4.8s",
				"```",
			}, "\n"),
			want: []string{
				"- 通过率：**100%** <font color='green'>+2%</font>",
				"- P99 延迟：**42 ms** <font color='red'>-18.4%</font>",
				"- 错误率：**0 ERROR** <font color='grey'>· 18h clean</font>",
				"- Build Time：**4.8s**",
			},
			notWant: []string{"```metrics", "```"},
		},
		{
			name: "tilde metrics block with separator and escaped pipe",
			in: strings.Join([]string{
				"~~~metrics",
				"| 指标 | 数值 | 变化 |",
				"| --- | --- | --- |",
				"吞吐 A\\|B | 1.2k/s | ↑ 15%",
				"~~~",
			}, "\n"),
			want: []string{
				"- 吞吐 A|B：**1.2k/s** <font color='green'>↑ 15%</font>",
			},
			notWant: []string{"~~~metrics", "---"},
		},
		{
			name: "fenced metrics block with 4th-segment semantic tone drops raw token and applies color",
			in: strings.Join([]string{
				"```metrics",
				"单测通过率 | 99.8% | +0.4% · 1,428 / 1,431 | ok",
				"端到端构建 | 4m 18s | +34s · 接近 5m 预算 | warn",
				"发布阻塞项 | 1 项 | arm64 签名超时 | danger",
				"阻塞无副文 | 2 项 | | DANGER",
				"灰度节点 | 18 / 24 | 同步中 | info",
				"单测 | 绿 | -race 全绿",
				"成本 | $12 | -$5",
				"服务状态 | 正常 | ok",
				"产物包体积 | 14.2 MB | -180 KB · gzip 后",
				"```",
			}, "\n"),
			want: []string{
				"- 单测通过率：**99.8%** <font color='green'>+0.4% · 1,428 / 1,431</font>",
				"- 端到端构建：**4m 18s** <font color='orange'>+34s · 接近 5m 预算</font>",
				"- 发布阻塞项：**1 项** <font color='red'>· arm64 签名超时</font>",
				"- 阻塞无副文：**2 项**",
				"- 灰度节点：**18 / 24** <font color='blue'>· 同步中</font>",
				"- 单测：**绿** <font color='grey'>· -race 全绿</font>",
				"- 成本：**$12** <font color='red'>-$5</font>",
				"- 服务状态：**正常** <font color='grey'>· ok</font>",
				"- 产物包体积：**14.2 MB** <font color='red'>-180 KB · gzip 后</font>",
			},
			notWant: []string{"```metrics", "| ok", "| warn", "| danger", "· danger", "· DANGER", "· warn"},
		},
		{
			name: "inline and table 4-tier status micro-badges convert to native Feishu text_tag without touching code or unknown tiers",
			in: strings.Join([]string{
				"主干 [!ok:通过]，网关 [!warn:提醒]，签名 [!danger:风险]，预热 [!info:进行中]，保留 [!purple:紫字] 与 `[!ok:代码内保留]` 与 \\[!danger:已转义]。",
				"",
				"| 检查项 | 状态 | 建议 |",
				"| --- | --- | --- |",
				"| PR #418 | [!ok:通过] | ==直接合入== |",
				"| arm64 签名 | [!danger:阻塞] | 切备用节点 |",
				"",
				"```md",
				"[!ok:代码块内原样保留]",
				"```",
			}, "\n"),
			want: []string{
				"主干 <text_tag color='green'>通过</text_tag>，网关 <text_tag color='orange'>提醒</text_tag>，签名 <text_tag color='red'>风险</text_tag>，预热 <text_tag color='blue'>进行中</text_tag>，保留 [!purple:紫字] 与 `[!ok:代码内保留]` 与 \\[!danger:已转义]。",
				"| PR #418 | <text_tag color='green'>通过</text_tag> | **直接合入** |",
				"| arm64 签名 | <text_tag color='red'>阻塞</text_tag> | 切备用节点 |",
				"```md\n[!ok:代码块内原样保留]\n```",
			},
			notWant: []string{"[!ok:通过]", "[!warn:提醒]", "[!danger:风险]", "[!info:进行中]", "[!danger:阻塞]", "==直接合入=="},
		},
		{
			name: "fenced steps block converts all four statuses cleanly",
			in: strings.Join([]string{
				"```steps",
				"[x] 静态检查 | go vet 通过",
				"[~] 灰度验证 | 观察 15 分钟",
				"[!] 镜像推送 | 权限被拒",
				"- [ ] 全量发布 | 等待审批",
				"```",
			}, "\n"),
			want: []string{
				"<font color='green'>✓</font> **静态检查** <font color='grey'>· go vet 通过</font>",
				"<font color='blue'>▶</font> **灰度验证** <font color='grey'>· 观察 15 分钟</font>",
				"<font color='red'>✗</font> **镜像推送** <font color='grey'>· 权限被拒</font>",
				"<font color='grey'>○</font> 全量发布 <font color='grey'>· 等待审批</font>",
			},
			notWant: []string{"```steps", "[x]", "[~]", "[!]", "[ ]"},
		},
		{
			name: "all five GitHub/Calico callout kinds render as native Feishu text_tag blockquotes",
			in: strings.Join([]string{
				"> [!NOTE] 背景说明",
				"> 仅影响灰度集群。",
				"",
				"> [!TIP]",
				"> 可直接点击下方按钮确认。",
				"",
				"> [!IMPORTANT] 接口变更",
				"> 新增字段兼容旧客户端。",
				"",
				"> [!WARNING] 灰度注意事项",
				"> 切流前请确认回滚脚本就绪。",
				"",
				"> [!CAUTION] 生产库操作",
				"> - [x] 已完成演练",
				"> - [ ] 待审批",
			}, "\n"),
			want: []string{
				"> <text_tag color='blue'>说明</text_tag> **背景说明**",
				"> 仅影响灰度集群。",
				"> <text_tag color='green'>提示</text_tag>",
				"> 可直接点击下方按钮确认。",
				"> <text_tag color='purple'>重要</text_tag> **接口变更**",
				"> <text_tag color='orange'>注意</text_tag> **灰度注意事项**",
				"> <text_tag color='red'>风险</text_tag> **生产库操作**",
				"> - <font color='green'>✓</font> 已完成演练",
				"> - <font color='grey'>○</font> 待审批",
			},
			notWant: []string{"[!NOTE]", "[!TIP]", "[!IMPORTANT]", "[!WARNING]", "[!CAUTION]", "- [x]", "- [ ]"},
		},
		{
			name: "fenced svg mermaid and html-card degrade to clean titled placeholders without leaking markup",
			in: strings.Join([]string{
				"```svg",
				`<svg viewBox="0 0 400 200"><title>数据流架构</title><rect x="0" y="0" width="100" height="40"/></svg>`,
				"```",
				"",
				"```mermaid",
				"sequenceDiagram",
				"  title 审批回调时序",
				"  User->>Bot: 点击按钮",
				"```",
				"",
				`~~~html-card title="发布看板"`,
				`<style>.box{color:red}</style><div class="box"><h2>发布总览</h2><p>99.9%</p></div>`,
				"~~~",
				"",
				"```html preview",
				"<h1>本地预览卡片</h1><div>内容</div>",
				"```",
			}, "\n"),
			want: []string{
				"> <font color='grey'>[SVG 图表：数据流架构 · 请在 Calico 查看完整图示]</font>",
				"> <font color='grey'>[时序图：审批回调时序 · 请在 Calico 查看完整图表]</font>",
				"> <font color='grey'>[HTML 卡片：发布看板 · 请在 Calico 查看交互视图]</font>",
				"> <font color='grey'>[HTML 卡片：本地预览卡片 · 请在 Calico 查看交互视图]</font>",
			},
			notWant: []string{"<svg", "viewBox", "sequenceDiagram", "<style>", `<div class="box"`, "```svg", "```mermaid", "html-card", "html preview"},
		},
		{
			name: "collapsible details blocks unwrap cleanly including inline nested and code-containing forms",
			in: strings.Join([]string{
				"<details><summary>展开详细日志</summary>",
				"- 第一项：构建通过",
				"- 第二项：单测全绿",
				"</details>",
				"",
				"<details open><summary>单行详情</summary>已确认无残留</details>",
				"",
				"<details>",
				"<summary>含代码块</summary>",
				"```html",
				"</details>",
				"```",
				"</details>",
			}, "\n"),
			want: []string{
				"**▸ 展开详细日志**",
				"- 第一项：构建通过",
				"- 第二项：单测全绿",
				"**▸ 单行详情**",
				"已确认无残留",
				"**▸ 含代码块**",
				"```html\n</details>\n```",
			},
			notWant: []string{"<details>", "<details open>", "<summary>", "</summary>"},
		},
		{
			name: "oversized details block is capped cleanly with hint",
			in:   "<details><summary>完整构建日志</summary>\n" + strings.Repeat("构建日志输出行内容较长测试截断效果。", 60) + "\n</details>",
			want: []string{
				"**▸ 完整构建日志**",
				"其余内容请在 Calico 展开查看",
			},
			notWant: []string{"<details>", "<summary>", "</details>"},
		},
		{
			name: "ordinary fenced code blocks preserve syntax and indentation verbatim and normalize tilde fences",
			in: strings.Join([]string{
				"~~~go",
				"func main() {",
				"    xs := []string{}",
				"    // > [!NOTE] <details> ==keep==",
				"}",
				"~~~",
			}, "\n"),
			want: []string{
				"```go",
				"func main() {",
				"    xs := []string{}",
				"    // > [!NOTE] <details> ==keep==",
				"}",
				"```",
			},
			notWant: []string{"~~~go", "<text_tag"},
		},
		{
			name: "headings task lists kbd mark math images raw HTML and code spans",
			in: strings.Join([]string{
				"## 核心结论",
				"### **已经加粗**",
				"按下 <kbd>Cmd</kbd>+<kbd>K</kbd> 打开面板，重点关注 ==灰度开关==（但 `==代码内保留==`、`a==b`、`x == y` 与 `main()` 原样保留）。",
				"花费 $50 - $100，公式 $x^2 + y_1$ 与 \\(\\alpha + \\beta\\) 正常渲染。",
				"$$",
				"E = mc^2",
				"$$",
				"本地图 ![系统架构](/tmp/arch.png)，外链图 ![趋势图](https://example.com/chart.png)，飞书图 ![截图](img_v3_02ab_1234)。",
				"<!-- hidden comment --><strong>强调</strong> 与 <a href=\"https://example.com\">链接</a> 与 <div class=\"x\"><span>普通文字</span></div>，泛型 map<string, int> 与 a < b。",
				"保留飞书标签：<font color='blue'>蓝字</font> <text_tag color='green'>已通过</text_tag> <at id=ou_abc123></at>",
				"***",
			}, "\n"),
			want: []string{
				"**核心结论**",
				"**已经加粗**",
				"按下 `Cmd`+`K` 打开面板，重点关注 **灰度开关**（但 `==代码内保留==`、`a==b`、`x == y` 与 `main()` 原样保留）。",
				"花费 $50 - $100，公式 `x^2 + y_1` 与 `\\alpha + \\beta` 正常渲染。",
				"`E = mc^2`",
				"<font color='grey'>[图片：系统架构 · 请在 Calico 查看]</font>",
				"[图片：趋势图](https://example.com/chart.png)",
				"![截图](img_v3_02ab_1234)",
				"**强调** 与 [链接](https://example.com) 与 普通文字，泛型 map<string, int> 与 a < b。",
				"保留飞书标签：<font color='blue'>蓝字</font> <text_tag color='green'>已通过</text_tag> <at id=ou_abc123></at>",
				"---",
			},
			notWant: []string{
				"## 核心结论", "****已经加粗****", "<kbd>", "</kbd>", "==灰度开关==",
				"$$", `\(`, `\)`, "/tmp/arch.png", "<!-- hidden", "<strong>", "<div", "<span", "***",
			},
		},
		{
			name: "standard GFM table is preserved while inline unsupported tags inside cells are cleaned",
			in: strings.Join([]string{
				"| 项目 | 快捷键 | 状态 |",
				"| --- | --- | --- |",
				"| 搜索 | <kbd>Cmd</kbd>+<kbd>K</kbd> | ==已上线== |",
				"| 跳转 | `Ctrl+J` | 正常<br>稳定 |",
			}, "\n"),
			want: []string{
				"| 项目 | 快捷键 | 状态 |",
				"| --- | --- | --- |",
				"| 搜索 | `Cmd`+`K` | **已上线** |",
				"| 跳转 | `Ctrl+J` | 正常<br>稳定 |",
			},
			notWant: []string{"<kbd>", "==已上线=="},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := sanitizeFeishuCardText(tc.in)
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Fatalf("sanitizeFeishuCardText missing %q\n--- got ---\n%s", w, got)
				}
			}
			for _, bad := range tc.notWant {
				if strings.Contains(got, bad) {
					t.Fatalf("sanitizeFeishuCardText leaked raw syntax %q\n--- got ---\n%s", bad, got)
				}
			}
			// Idempotency: running the sanitizer a second time must be a no-op.
			if got2 := sanitizeFeishuCardText(got); got2 != got {
				t.Fatalf("sanitizeFeishuCardText is not idempotent:\n--- first ---\n%s\n--- second ---\n%s", got, got2)
			}
		})
	}
}

func TestClipFeishuCardMarkdownBalancesTagsAndFences(t *testing.T) {
	t.Parallel()

	// Cutting mid-<font> closes </font> cleanly.
	withFont := "前缀 <font color='green'>" + strings.Repeat("好消息", 30) + "</font>"
	clippedFont := clipFeishuCardMarkdown(withFont, 40)
	if !strings.Contains(clippedFont, "</font>…") {
		t.Fatalf("expected balanced </font>… on clipped font tag, got %q", clippedFont)
	}

	// Cutting mid-opening tag drops the partial "<font..." fragment.
	midTag := strings.Repeat("甲", 20) + "<font color='orange'>提醒</font>"
	clippedMid := clipFeishuCardMarkdown(midTag, 28)
	if strings.Contains(clippedMid, "<font") {
		t.Fatalf("expected truncated partial <font tag to be trimmed, got %q", clippedMid)
	}

	// Cutting inside a fenced code block appends closing ``` fence.
	withCode := "说明：\n```go\n" + strings.Repeat("fmt.Println(\"hello\")\n", 10) + "```"
	clippedCode := clipFeishuCardMarkdown(withCode, 50)
	if strings.Count(clippedCode, "```") != 2 {
		t.Fatalf("expected balanced ``` code fence after clip, got:\n%s", clippedCode)
	}
}

func TestFeishuCardsEndToEndRichMarkdownSanitization(t *testing.T) {
	t.Parallel()

	richReply := strings.Join([]string{
		"> [!WARNING] 灰度注意事项",
		"> 切流前请确认回滚脚本就绪。",
		"",
		"```metrics",
		"通过率 | 100% | +2% | ok",
		"端到端构建 | 4m 18s | +34s · 接近预算 | warn",
		"发布阻塞项 | 1 项 | arm64 签名超时 | danger",
		"P99 延迟 | 42 ms | -18.4%",
		"```",
		"",
		"主干鉴权 [!ok:通过]，镜像补签 [!danger:风险]，缓存预热 [!info:进行中]。",
		"",
		"```steps",
		"[x] 静态检查 | go vet 通过",
		"[~] 灰度放量 | 观察中",
		"```",
		"",
		"```svg",
		`<svg viewBox="0 0 100 50"><title>依赖图</title></svg>`,
		"```",
		"",
		"```html-card title=\"实时看板\"",
		"<div class='x'>card</div>",
		"```",
		"",
		"<details><summary>展开详细日志</summary>",
		"按下 <kbd>Cmd</kbd>+<kbd>R</kbd> 刷新，关注 ==P99== 波动。",
		"</details>",
	}, "\n")

	rawForbidden := []string{
		"[!WARNING]", "```metrics", "```steps", "```svg", "```html-card",
		"<svg", "<details>", "<summary>", "</details>", "<kbd>", "==P99==",
		"[!ok:", "[!warn:", "[!danger:", "[!info:", "| danger", "| warn", "| ok",
	}

	assertRichCardClean := func(t *testing.T, label, rawJSON string) {
		t.Helper()
		var doc struct {
			Schema string `json:"schema"`
			Config struct {
				Summary struct {
					Content string `json:"content"`
				} `json:"summary"`
			} `json:"config"`
			Body struct {
				Elements []map[string]any `json:"elements"`
			} `json:"body"`
		}
		if err := json.Unmarshal([]byte(rawJSON), &doc); err != nil {
			t.Fatalf("%s: invalid JSON: %v\n%s", label, err, rawJSON)
		}
		if doc.Schema != "2.0" {
			t.Fatalf("%s: schema = %q, want 2.0", label, doc.Schema)
		}
		for _, bad := range rawForbidden {
			if strings.Contains(rawJSON, bad) {
				t.Fatalf("%s: card JSON leaked raw syntax %q:\n%s", label, bad, rawJSON)
			}
		}
		// Summary must be clean plain text with no raw tags or Feishu markup tags.
		summary := doc.Config.Summary.Content
		for _, bad := range []string{"<text_tag", "<font", "[!WARNING]", "```", "<details"} {
			if strings.Contains(summary, bad) {
				t.Fatalf("%s: config.summary.content leaked tag %q: %q", label, bad, summary)
			}
		}
		if !strings.Contains(summary, "灰度注意事项") {
			t.Fatalf("%s: unexpected summary %q", label, summary)
		}
	}

	// 1. Entry card (Feishu WS interactive card path).
	entry := &Entry{
		ID:      "e_rich_card",
		Topic:   "灰度发布",
		Text:    richReply,
		Options: []string{"继续放量", "先观望"},
	}
	entryJSON, err := marshalCardJSON(buildFeishuEntryCardWithMention(entry, "http://127.0.0.1:7788/#/calico", "", "ou_owner_1"))
	if err != nil {
		t.Fatal(err)
	}
	assertRichCardClean(t, "buildFeishuEntryCardWithMention", entryJSON)

	// 2. Notices batch card (larkCard / buildFeishuNoticesCard path).
	noticesJSON := buildFeishuNoticesCard([]notice{{
		topic:   "灰度发布",
		text:    richReply,
		options: []string{"继续放量", "先观望"},
	}}, "http://127.0.0.1:7788/#/calico", "ou_owner_1")
	assertRichCardClean(t, "buildFeishuNoticesCard", noticesJSON)

	// 3. Notice helper card path (buildFeishuNoticeCard).
	noticeCardJSON, err := marshalCardJSON(buildFeishuNoticeCard("Calico · 巡检结果", "blue", richReply, "http://127.0.0.1:7788/#/calico"))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range rawForbidden {
		if strings.Contains(noticeCardJSON, bad) {
			t.Fatalf("buildFeishuNoticeCard leaked raw syntax %q:\n%s", bad, noticeCardJSON)
		}
	}

	// 4. cardSummary & plain-text helpers directly on rich-block-only & status-badge messages.
	if s := cardSummary([]notice{{text: "```metrics\n通过率 | 100% | +2%\n```"}}); s != "通过率：100% +2%" {
		t.Fatalf("cardSummary(metrics) = %q, want %q", s, "通过率：100% +2%")
	}
	if s := cardSummary([]notice{{text: "```metrics\n发布阻塞项 | 1 项 | arm64 签名超时 | danger\n```"}}); s != "发布阻塞项：1 项 · arm64 签名超时" {
		t.Fatalf("cardSummary(metrics 4-part) = %q, want %q", s, "发布阻塞项：1 项 · arm64 签名超时")
	}
	if s := cardSummary([]notice{{text: "主干 [!ok:通过]，仅剩 ==arm64 补签== [!danger:阻塞]"}}); s != "主干 通过，仅剩 arm64 补签 阻塞" {
		t.Fatalf("cardSummary(status+mark) = %q, want %q", s, "主干 通过，仅剩 arm64 补签 阻塞")
	}
	if s := sanitizeFeishuCardSubtitle("主干 [!ok:通过]，==重点结论== [!info:进行中]"); s != "主干 通过，重点结论 进行中" {
		t.Fatalf("sanitizeFeishuCardSubtitle(status+mark) = %q, want %q", s, "主干 通过，重点结论 进行中")
	}
	if s := cleanSearchReplyInline("主干 [!ok:通过]，==重点结论== [!warn:关注]"); s != "主干 通过，重点结论 关注" {
		t.Fatalf("cleanSearchReplyInline(status+mark) = %q, want %q", s, "主干 通过，重点结论 关注")
	}
	if s := cardSummary([]notice{{text: "<details><summary>展开详细日志</summary>\n第一行\n</details>"}}); s != "展开详细日志" {
		t.Fatalf("cardSummary(details) = %q, want %q", s, "展开详细日志")
	}
}
