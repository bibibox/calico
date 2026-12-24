package calico

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A fake lark-cli: says who is logged in, and writes what it was asked to send.
func fakeLark(t *testing.T) string {
	dir := t.TempDir()
	sent := filepath.Join(dir, "sent")
	script := `#!/bin/sh
if [ "$1" = auth ]; then echo '{"identities":{"bot":{"available":true},"user":{"openId":"ou_test","userName":"T"}}}'; exit 0; fi
printf '%s\n' "$@" >> "` + sent + `"
`
	if err := writeExecFile(filepath.Join(dir, "lark-cli"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	binCache.Delete("lark-cli")
	lark.get(true)
	t.Cleanup(func() { binCache.Delete("lark-cli"); lark.get(true) })
	return sent
}

func TestLarkNotify(t *testing.T) {
	sent := fakeLark(t)
	sp := &Super{st: &State{Settings: Settings{NotifyLark: true, NotifyLevel: "normal"}}}

	// Looking at Calico: held back.
	sp.Seen("http://hub:7788")
	sp.queueNotifyLocked("calico", "做完了", "", nil, false)
	sp.sendNotifications()
	if _, err := os.Stat(sent); err == nil {
		t.Fatal("sent while you were looking")
	}

	// Away: sent, as the bot, to the logged-in user, with a link.
	sp.seenAt = time.Now().Add(-5 * time.Minute)
	sp.notifyAt = time.Time{}
	sp.queueNotifyLocked("calico", "报告：都好了", "", nil, false)
	sp.sendNotifications()
	b, err := os.ReadFile(sent)
	if err != nil {
		t.Fatal("nothing sent")
	}
	got := string(b)
	wantURL := `"default_url":"http://hub:7788/?lk_mobile_jump_to_browser=true&lk_jump_to_browser=true#/calico"`
	for _, want := range []string{"--as\nbot", "--user-id\nou_test", "--msg-type\ninteractive", `"schema":"2.0"`, "报告：都好了", wantURL} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, "做完了") {
		t.Error("the held-back message went out later")
	}
}

func TestLarkTextFallbackAndEndpoint(t *testing.T) {
	dir := t.TempDir()
	sent := filepath.Join(dir, "sent")
	script := `#!/bin/sh
if [ "$1" = auth ]; then echo '{"identities":{"bot":{"available":true},"user":{"openId":"ou_fb","userName":"Alex"}}}'; exit 0; fi
for a in "$@"; do
  if [ "$a" = interactive ]; then echo "card refused" >&2; exit 1; fi
done
printf '%s\n' "$@" >> "` + sent + `"
`
	if err := writeExecFile(filepath.Join(dir, "lark-cli"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	binCache.Delete("lark-cli")
	lark.get(true)
	t.Cleanup(func() { binCache.Delete("lark-cli"); lark.get(true) })

	if err := larkSend([]notice{{text: "兜底消息"}}, "http://hub:7788/#/calico"); err != nil {
		t.Fatalf("larkSend text fallback error: %v", err)
	}
	b, err := os.ReadFile(sent)
	if err != nil {
		t.Fatal("fallback text was not sent")
	}
	got := string(b)
	for _, want := range []string{"--as\nbot", "--user-id\nou_fb", "--text", "兜底消息", "lk_mobile_jump_to_browser=true"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in fallback output:\n%s", want, got)
		}
	}

	_, _, call := newPendingTestEnv(t)
	rec := call(http.MethodGet, "/api/super/lark?fresh", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/lark = %d %s", rec.Code, rec.Body.String())
	}
	var larkResp struct {
		Ready   bool   `json:"ready"`
		Who     string `json:"who"`
		Problem string `json:"problem"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &larkResp); err != nil {
		t.Fatal(err)
	}
	if !larkResp.Ready || larkResp.Who != "Alex" || larkResp.Problem != "" {
		t.Fatalf("/api/super/lark = %+v, want ready=true who=Alex", larkResp)
	}

	rec = call(http.MethodPatch, "/api/super/settings", map[string]any{"notify_lark": true})
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH notify_lark = %d %s", rec.Code, rec.Body.String())
	}
	rec = call(http.MethodGet, "/api/super/integrations", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/super/integrations = %d %s", rec.Code, rec.Body.String())
	}
	var intResp struct {
		Notify struct {
			NotifyLark bool `json:"notify_lark"`
		} `json:"notify"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &intResp); err != nil {
		t.Fatal(err)
	}
	if !intResp.Notify.NotifyLark {
		t.Fatalf("expected integrations.notify.notify_lark=true after PATCH")
	}
}

func TestLarkJumpURL(t *testing.T) {
	cases := map[string]string{
		"":                                    "",
		"http://hub:7788/#/calico":            "http://hub:7788/?lk_mobile_jump_to_browser=true&lk_jump_to_browser=true#/calico",
		"http://hub:7788":                     "http://hub:7788/?lk_mobile_jump_to_browser=true&lk_jump_to_browser=true",
		"https://calico.example/app?x=1#/p/2": "https://calico.example/app?x=1&lk_mobile_jump_to_browser=true&lk_jump_to_browser=true#/p/2",
	}
	for in, want := range cases {
		got := larkJumpURL(in)
		if got != want {
			t.Fatalf("larkJumpURL(%q) = %q, want %q", in, got, want)
		}
		// Idempotent when called a second time.
		if got2 := larkJumpURL(got); got2 != want {
			t.Fatalf("second larkJumpURL(%q) = %q, want %q", got, got2, want)
		}
	}
}

func TestCardSummary(t *testing.T) {
	got := cardSummary([]notice{{text: "写完了"}, {tone: "blocked", text: "测试：**fix-flaky-test** 在等你批准 `go test`"}, {text: "### 后面的"}})
	if want := "测试：fix-flaky-test 在等你批准 go test"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := cardSummary([]notice{{text: "\n- **完成**：好了"}}); got != "完成：好了" {
		t.Errorf("got %q", got)
	}
}

func TestQuote(t *testing.T) {
	sp := &Super{st: &State{Workers: map[string]*Worker{"rn": {Name: "rn", Task: "写发布说明"}}}}
	sp.st.Entries = []*Entry{{ID: "e1", Role: "user", Text: "查一下分页\n\n附件：\n/x/a.png\n\n[The human picked where this runs: spawn with --kind codex]"}}
	sp.st.Triggers = []*Trigger{
		{ID: "t1", Source: "chat", Ref: "e1"},
		{ID: "t2", Source: "worker", From: "rn", Ref: "rn"},
		{ID: "t3", Source: "timer", Text: "每天看一眼 CI"},
	}
	cases := map[string]string{"#t1": "你：查一下分页 📎", "e1": "你：查一下分页 📎", "t2": "rn：写发布说明", "t3": "定时：每天看一眼 CI"}
	for id, want := range cases {
		q := sp.quoteLocked(id)
		if q == nil || q.line() != want {
			t.Errorf("%s: got %+v, want %q", id, q, want)
		}
	}
	if sp.quoteLocked("t99") != nil || sp.quoteLocked("") != nil {
		t.Error("unknown ids should give no quote")
	}
}

func TestCalicoQuote(t *testing.T) {
	sp := &Super{st: &State{Entries: []*Entry{{ID: "e1", Role: "calico", Text: "要我开 PR 吗？"}, {ID: "e2", Role: "user", Text: "x"}}}}
	if q := sp.calicoQuoteLocked("e1"); q == nil || q.line() != "Calico：要我开 PR 吗？" {
		t.Errorf("got %+v", q)
	}
	if sp.calicoQuoteLocked("e2") != nil || sp.calicoQuoteLocked("") != nil {
		t.Error("only Calico's messages are quoted")
	}
}

// legacyLarkFooterMarkdown is the footer older Calico versions appended to
// every card; inbound quotes of those cards must still drop it.
const legacyLarkFooterMarkdown = "<font color='grey'>Calico · 你的个人 Super Agent · </font>[官网主页](" + legacyCalicoHomepageURL + ")"

func TestLarkCardsEndWithoutFooter(t *testing.T) {
	checkCard := func(t *testing.T, name, raw string) {
		t.Helper()
		var doc struct {
			Schema string `json:"schema"`
			Body   struct {
				Elements []map[string]any `json:"elements"`
			} `json:"body"`
		}
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			t.Fatalf("%s: unmarshal card: %v\n%s", name, err, raw)
		}
		if doc.Schema != "2.0" {
			t.Fatalf("%s: schema = %q, want 2.0", name, doc.Schema)
		}
		n := len(doc.Body.Elements)
		if n == 0 || doc.Body.Elements[n-1]["tag"] != "button" {
			t.Fatalf("%s: card must end with the open-Calico button, got %#v", name, doc.Body.Elements)
		}
		if strings.Contains(raw, "官网主页") || strings.Contains(raw, legacyCalicoHomepageURL) {
			t.Fatalf("%s: card still links the retired homepage: %s", name, raw)
		}
	}

	for _, legacy := range []string{
		legacyLarkFooterMarkdown,
		"Calico · 你的个人 Super Agent · [官网主页](" + legacyCalicoHomepageURL + ")",
		"<font color='grey'>Calico · 在手机上养边牧，放牧一群 Agent · </font>[官网主页](" + legacyCalicoHomepageURL + ")",
	} {
		if !isLegacyLarkFooterLine(legacy) {
			t.Fatalf("isLegacyLarkFooterLine must match footer of older cards: %q", legacy)
		}
	}
	if isLegacyLarkFooterLine("[官网主页](" + legacyCalicoHomepageURL + ") 欢迎查看") {
		t.Fatal("isLegacyLarkFooterLine must keep user text that merely links the old homepage")
	}

	checkCard(t, "larkCard", larkCard([]notice{{text: "你好"}}, "http://hub:7788/#/calico"))

	entryRaw, err := marshalCardJSON(buildFeishuEntryCard(&Entry{ID: "e1", Text: "完成了"}, "http://hub:7788/#/calico", ""))
	if err != nil {
		t.Fatal(err)
	}
	checkCard(t, "buildFeishuEntryCard", entryRaw)

	testRaw, err := marshalCardJSON(buildFeishuTestCard("http://hub:7788/#/calico"))
	if err != nil {
		t.Fatal(err)
	}
	checkCard(t, "buildFeishuTestCard", testRaw)

	noticeRaw, err := marshalCardJSON(buildFeishuNoticeCard("Calico · 配对成功", "green", "已配对", "http://hub:7788/#/calico"))
	if err != nil {
		t.Fatal(err)
	}
	checkCard(t, "buildFeishuNoticeCard", noticeRaw)
}

func TestLarkStatusCardHeaderNoRedundantCalicoPrefix(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		raw         string
		wantTitle   string
		wantTpl     string
		wantSub     string
		wantHas     bool
		wantSummary string
	}{
		{
			name: "orange single card with topic merges into title and keeps readable worker label in subtitle",
			raw: larkCard([]notice{{
				topic:       "发版打磨",
				workerLabel: "橙红卡主标题去重",
				options:     []string{"立即发版", "再看看"},
				text:        "是否立即执行正式发版？",
			}}, ""),
			wantTitle:   "发版打磨 · 需要你",
			wantTpl:     "orange",
			wantSub:     "橙红卡主标题去重",
			wantHas:     true,
			wantSummary: "是否立即执行正式发版？",
		},
		{
			name: "orange untagged card falls back to 需要你 and omits body-duplicate subtitle",
			raw: larkCard([]notice{{
				check: true,
				text:  "请确认回滚预案是否完整。",
			}}, ""),
			wantTitle:   "需要你",
			wantTpl:     "orange",
			wantSub:     "",
			wantHas:     false,
			wantSummary: "请确认回滚预案是否完整。",
		},
		{
			name: "red single card with topic merges into title and omits body-duplicate subtitle",
			raw: larkCard([]notice{{
				topic: "发布巡检",
				tone:  "error",
				text:  "校验 checksums.txt 失败。",
			}}, ""),
			wantTitle:   "发布巡检 · 出错了",
			wantTpl:     "red",
			wantSub:     "",
			wantHas:     false,
			wantSummary: "校验 checksums.txt 失败。",
		},
		{
			name: "red untagged card falls back to 出错了 and omits body-duplicate subtitle",
			raw: larkCard([]notice{{
				tone: "error",
				text: "构建任务意外退出。",
			}}, ""),
			wantTitle:   "出错了",
			wantTpl:     "red",
			wantSub:     "",
			wantHas:     false,
			wantSummary: "构建任务意外退出。",
		},
		{
			name: "orange multi-topic batch compacts topics in title and shows count only in subtitle",
			raw: larkCard([]notice{
				{topic: "发版上线", options: []string{"继续", "回滚"}, text: "是否继续？"},
				{topic: "数据库迁移", check: true, text: "请核对索引"},
				{topic: "监控告警", text: "已收敛"},
			}, ""),
			wantTitle:   "发版上线等 3 个话题 · 需要你",
			wantTpl:     "orange",
			wantSub:     "待你拍板（2 项）",
			wantHas:     true,
			wantSummary: "请核对索引",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			doc := parseCardDoc(t, tc.raw)
			gotTit, gotTpl := cardHeaderTitle(t, doc)
			if gotTit != tc.wantTitle || gotTpl != tc.wantTpl {
				t.Fatalf("header = (%q, %q), want (%q, %q)", gotTit, gotTpl, tc.wantTitle, tc.wantTpl)
			}
			if strings.HasPrefix(gotTit, "Calico · ") {
				t.Fatalf("status card title must not repeat Calico prefix: %q", gotTit)
			}
			gotSub, has := cardHeaderSubtitle(doc)
			if has != tc.wantHas || gotSub != tc.wantSub {
				t.Fatalf("subtitle = (%q, %v), want (%q, %v)", gotSub, has, tc.wantSub, tc.wantHas)
			}
			if doc.Config.Summary.Content != tc.wantSummary {
				t.Fatalf("config.summary.content = %q, want %q", doc.Config.Summary.Content, tc.wantSummary)
			}
		})
	}

	// Resolved grey card (with and without topic) via buildFeishuEntryCard keeps clean header without duplicating body in subtitle.
	resolvedTagged, err := marshalCardJSON(buildFeishuEntryCard(&Entry{
		ID:      "e_res_1",
		Topic:   "发版打磨",
		Text:    "是否立即执行正式发版？",
		Options: []string{"立即发版", "再看看"},
	}, "", "已选择：立即发版"))
	if err != nil {
		t.Fatal(err)
	}
	resDoc := parseCardDoc(t, resolvedTagged)
	if tit, tpl := cardHeaderTitle(t, resDoc); tit != "发版打磨 · 已处理" || tpl != "grey" {
		t.Fatalf("resolved tagged header = (%q, %q), want (发版打磨 · 已处理, grey)", tit, tpl)
	}
	if sub, has := cardHeaderSubtitle(resDoc); has {
		t.Fatalf("resolved tagged subtitle = (%q, %v), want omitted", sub, has)
	}
	if resDoc.Config.Summary.Content != "是否立即执行正式发版？" {
		t.Fatalf("resolved tagged summary = %q, want 是否立即执行正式发版？", resDoc.Config.Summary.Content)
	}

	resolvedUntagged, err := marshalCardJSON(buildFeishuEntryCard(&Entry{
		ID:    "e_res_2",
		Text:  "请确认回滚预案。",
		Check: true,
	}, "", "已标记处理"))
	if err != nil {
		t.Fatal(err)
	}
	resUntaggedDoc := parseCardDoc(t, resolvedUntagged)
	if tit, tpl := cardHeaderTitle(t, resUntaggedDoc); tit != "已处理" || tpl != "grey" {
		t.Fatalf("resolved untagged header = (%q, %q), want (已处理, grey)", tit, tpl)
	}
	if sub, has := cardHeaderSubtitle(resUntaggedDoc); has {
		t.Fatalf("resolved untagged subtitle = (%q, %v), want omitted", sub, has)
	}
	if resUntaggedDoc.Config.Summary.Content != "请确认回滚预案。" {
		t.Fatalf("resolved untagged summary = %q, want 请确认回滚预案。", resUntaggedDoc.Config.Summary.Content)
	}
}
