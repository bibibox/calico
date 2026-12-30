package calico

import (
	"reflect"
	"strings"
	"testing"
)

func TestProjectDeliveryScan(t *testing.T) {
	// ^ stands for a backtick, which a raw string cannot hold.
	cases := []struct {
		name, text string
		want       []projectDelivery
	}{{
		name: "links",
		text: `完成了：
- [交互稿](</Users/u/Documents/含 空格/Home.html>)
- [文档](/Users/me/out/report.pdf "PDF")
- ![预览图](/Users/me/out/shot.png)
- [^notes.md^](file:///Users/me/out/%E7%AC%94%E8%AE%B0/notes.md)
- [附录](/Users/me/out/a\(1\).pdf)
- [明细](sandbox:/Users/me/out/units.csv)
- [/Users/me/out/raw.csv](~/out/raw.csv#sheet)
已交付 [终稿](/Users/me/out/final.pdf)，参考 [设计](/Users/me/out/design.md)。`,
		want: []projectDelivery{
			{Path: "/Users/u/Documents/含 空格/Home.html", Title: "交互稿", alone: true},
			{Path: "/Users/me/out/report.pdf", Title: "文档", alone: true},
			{Path: "/Users/me/out/shot.png", Title: "预览图", alone: true},
			{Path: "/Users/me/out/笔记/notes.md", Title: "notes.md", alone: true},
			{Path: "/Users/me/out/a(1).pdf", Title: "附录", alone: true},
			{Path: "/Users/me/out/units.csv", Title: "明细", alone: true},
			{Path: "~/out/raw.csv", Title: "raw.csv", alone: true},
			{Path: "/Users/me/out/final.pdf", Title: "终稿"},
			{Path: "/Users/me/out/design.md", Title: "设计"},
		},
	}, {
		name: "links that deliver nothing",
		text: `改动在 [notebook.go](/Users/me/calico/internal/calico/notebook.go)、[README.md](/Users/me/calico/README.md:12) 和 [设计](/Users/me/calico/docs/design.md#L5)。
参考 [PR](https://github.com/x/y/pull/1)、[说明](docs/guide.md)、[会话](#s12)、[远程](file://host/Users/me/a.pdf)、[沙箱](sandbox://host/Users/me/a.pdf)。
[内网](//intranet.example.com/app/report.pdf) [共享](file:////intranet.example.com/app/report.pdf)
实现依据 [README](/Users/u/project/README.md)，不作改动。
截图 [a](/tmp/shot.png)、[b](/private/var/folders/x/T/a.png)、[c](/Users/me/.calico/uploads/a.png)、[d](/Users/me/.claude/plans/p.md)、[e](/Users/me/Library/Caches/x/a.pdf)、[f](/api/file?path=/Users/me/out/a.pdf)`,
	}, {
		name: "standalone paths in a delivery context",
		text: `已生成报告：^/Users/me/out/report.pdf^
我读取了 ^/Users/me/in/spec.pdf^ 和 /Users/me/in/data.csv。
产物如下：

- ^~/out/a.html^
- /Users/me/out/b.csv。
- 运行 ^open /Users/me/out/c.pdf^ 查看

已保存到 /Users/me/out/报告.docx中，另见 ^/Users/me/My\ Docs/x.pdf^。

| 产物 | 位置 |
|---|---|
| 设计稿 | ^/Users/me/.codex/worktrees/a1/app/docs/ui.md^ |`,
		want: []projectDelivery{
			{Path: "/Users/me/out/report.pdf", Title: "report.pdf"},
			{Path: "~/out/a.html", Title: "a.html"},
			{Path: "/Users/me/out/b.csv", Title: "b.csv"},
			{Path: "/Users/me/My Docs/x.pdf", Title: "x.pdf"},
			{Path: "/Users/me/out/报告.docx", Title: "报告.docx"},
			{Path: "/Users/me/.codex/worktrees/a1/app/docs/ui.md", Title: "ui.md"},
		},
	}, {
		name: "standalone paths that deliver nothing",
		text: `已生成以下内容：
^^^html
<a href="/Users/me/out/in-fence.html">/Users/me/out/fence.pdf</a>
^^^
输出：https://example.com/Users/me/out/c.pdf、example.com/Users/me/out/d.pdf、host:/data/e.csv、./out/f.pdf、//intranet.example.com/h.pdf
改动已保存：/Users/me/calico/web/app.md:12、^/Users/me/calico/internal/x.go^、/Users/me/out/g.pdfx
已生成 /Users/me/我的 文档/i.pdf`,
	}}
	for _, c := range cases {
		got := projectDeliveryScan(strings.ReplaceAll(c.text, "^", "`"), true)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", c.name, got, c.want)
		}
	}
}

func TestProjectDeliveries(t *testing.T) {
	msgs := []*Message{
		{Kind: "user", Text: "根据 [需求](/Users/me/in/spec.pdf) 和 /Users/me/in/data.csv 出一份报告", StartedAt: 1},
		{Kind: "assistant", Phase: "interim", Text: "先写 [草稿](/Users/me/out/draft.html)", StartedAt: 2},
		{Kind: "tool", Text: "已生成 [工具](/Users/me/out/tool.pdf)", StartedAt: 3},
		{Kind: "assistant", Text: "已生成 [报告](/Users/me/out/report.html) 和 [附图](/Users/me/out/fig.png)，依据 [需求](/Users/me/in/spec.pdf)。", StartedAt: 4},
		{Kind: "assistant", Error: true, Text: "[失败](/Users/me/out/err.pdf)", StartedAt: 5},
		{Kind: "assistant", Text: "⚠ 导出中断 [半成品](/Users/me/out/warn.pdf)", StartedAt: 6},
		{Kind: "user", Text: "/Users/me/out/report.html 第二页改一下", StartedAt: 7},
		{Kind: "assistant", Phase: "final", Text: "已更新 [新版报告](/Users/me/out/report.html)，另导出 `/Users/me/out/sheet.xlsx`。", StartedAt: 8},
	}
	want := []projectDelivery{
		{Path: "/Users/me/out/fig.png", Title: "附图", At: 4},
		{Path: "/Users/me/out/report.html", Title: "新版报告", At: 8, Prev: 4},
		{Path: "/Users/me/out/sheet.xlsx", Title: "sheet.xlsx", At: 8},
	}
	if got := projectDeliveries(msgs); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

// A delivered file's link alone on a later reply's line under the same title
// only lists it again; with other words, a new title or delivered nowhere
// before, it delivers.
func TestProjectDeliveriesListedAgain(t *testing.T) {
	msgs := []*Message{
		{Kind: "assistant", Text: "- [多目录项目](</Users/u/Old.png>)", StartedAt: 1},
		{Kind: "assistant", Text: "已生成 [深色模式](</Users/u/Dark.png>) 和 [浅色](/Users/u/Light.png)", StartedAt: 2},
		{Kind: "assistant", Text: "都还在：\n\n- [深色模式](</Users/u/Dark.png>)\n1. [多目录项目](</Users/u/Old.png>)\n- [浅色 v2](/Users/u/Light.png)\n- [新图](/Users/u/New.png)", StartedAt: 3},
		{Kind: "assistant", Text: "[深色模式](</Users/u/Dark.png>)\n- 已更新 [多目录项目](</Users/u/Old.png>)", StartedAt: 4},
	}
	want := []projectDelivery{
		{Path: "/Users/u/Dark.png", Title: "深色模式", At: 2, ref: 4},
		{Path: "/Users/u/Light.png", Title: "浅色 v2", At: 3, Prev: 2},
		{Path: "/Users/u/New.png", Title: "新图", At: 3},
		{Path: "/Users/u/Old.png", Title: "多目录项目", At: 4, Prev: 1}, // its listing at 3 is no delivery
	}
	if got := projectDeliveries(msgs); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}
