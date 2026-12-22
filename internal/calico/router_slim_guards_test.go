package calico

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func checkRouterDocBudget(t *testing.T, doc []byte) {
	t.Helper()
	const maxBytes = 5 << 10
	if len(doc) > maxBytes {
		t.Fatalf("router instructions: %d bytes, limit %d", len(doc), maxBytes)
	}
}

func TestValidateWorkerBriefExternalChannelTags(t *testing.T) {
	t.Parallel()

	rejected := []struct {
		name string
		text string
	}{
		{"feishu full tag", feishuGroupFeedbackTag + "\n发送者：Alice\n反馈内容：按钮错位"},
		{"feishu short tag", "[群只读反馈] 按钮错位"},
		{"feishu fullwidth brackets", "【群只读反馈 · 测试群】按钮错位"},
		{"feishu reply directive", "[受控回群指引：私下用 calico reply 汇报结论]"},
		{"pal mail tag", "[狗友来信 · 来自 Alice(alice) · 话题 peer:alice:sync · 类型：协查 · 模式：只读协查]\n请查一下"},
		{"good pal mail tag", "[好狗友来信 · Bob] 核对配置"},
		{"friend calico legacy tag", "[好友边牧来信 · 来自 好友小助手(pal1)]\n同步一份清单"},
		{"friend calico fullwidth", "【好友边牧来信 · 小助手】同步清单"},
		{"gitforge advise tag", "[模式：只读调研建议 · 线程 github:org/repo#12]\n检查下 PR"},
		{"gitforge fallback advise tag", "[模式：无在线订阅 Agent，降级为只读调研建议 · 线程 github:org/repo#12]"},
		{"en pal mail", "[Pal mail · Alice] check build"},
		{"en pal mail lowercase colon", "[pal mail: Bob] check build"},
		{"en peer mail", "[Peer mail · bob] sync status"},
		{"en group feedback", "[Group feedback · #ops] button broken"},
		{"en group read-only feedback", "[Group read-only feedback · #ops] check layout"},
		{"en read-only group feedback", "[Read-only group feedback] check layout"},
		{"en feishu group feedback", "[Feishu group feedback · #ops] layout bug"},
		{"en mode read-only advise", "[Mode: read-only advise · github:org/repo#8] review diff"},
	}
	for _, tc := range rejected {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			err := validateWorkerBrief(tc.text)
			if err == nil {
				t.Fatalf("validateWorkerBrief(%q) = nil, want error", tc.text)
			}
			msg := err.Error()
			if !strings.Contains(msg, "external channel routing tag") || !strings.Contains(msg, "self-contained worker brief") {
				t.Fatalf("error not actionable enough: %q", msg)
			}
		})
	}

	allowed := []struct {
		name string
		text string
	}{
		{"normal task", "Fix pagination tests in internal/calico and report results."},
		{"inline backticked tags", "Intercept copied tags like `[群只读反馈…]`, `[狗友来信…]`, `[好友边牧来信…]`, and `[Pal mail · Alice]` in spawn/send."},
		{"double backticked tag", "Ensure `` `[群只读反馈 · 仅调研]` `` is ignored when quoted in code."},
		{"fenced code block", "Test example:\n```text\n[狗友来信 · Alice]\n[Group read-only feedback · #ops]\n```\nHandle cleanly."},
		{"markdown link", "Review [Group feedback](https://example.com/feedback) and [Pal mail](https://example.com/pal)."},
		{"ordinary brackets", "Continue [topic: 登录排查] and fix [BUG-123] in [calico]."},
		{"prose without brackets", "Investigate group feedback about button alignment and check pal mail sync."},
	}
	for _, tc := range allowed {
		t.Run("allow_"+tc.name, func(t *testing.T) {
			if err := validateWorkerBrief(tc.text); err != nil {
				t.Fatalf("validateWorkerBrief(%q) unexpected error: %v", tc.text, err)
			}
		})
	}
}

func TestSpawnAndSendExternalTagGuardCLIAndAPI(t *testing.T) {
	t.Parallel()

	// 1. CLI parseSpawn & parseSend reject copied routing tags, allow backticked meta-mentions.
	if _, err := parseSpawn([]string{"--name", "wk-a", "[群只读反馈 · 仅调研] 查下按钮错位"}, nil, true); err == nil {
		t.Fatalf("parseSpawn should reject copied Feishu routing tag")
	}
	if _, err := parseSpawn([]string{"--name", "wk-a", "[Pal mail · Alice] check CI"}, nil, true); err == nil {
		t.Fatalf("parseSpawn should reject copied English Pal mail tag")
	}
	if _, err := parseSpawn([]string{"--name", "wk-a", "Add validation for `[群只读反馈…]` and `[Pal mail · ...]`"}, nil, true); err != nil {
		t.Fatalf("parseSpawn should allow backticked tag references: %v", err)
	}

	if _, err := parseSend([]string{"wk-a", "[狗友来信 · 来自 Alice(alice)] 帮忙核对"}, nil, true); err == nil {
		t.Fatalf("parseSend should reject copied Pal mail tag")
	}
	if _, err := parseSend([]string{"wk-a", "[Group read-only feedback · #ops] fix typo"}, nil, true); err == nil {
		t.Fatalf("parseSend should reject copied English group feedback tag")
	}
	sendBody, err := parseSend([]string{"--thread", "chat:main", "wk-a", "-"}, strings.NewReader("Please re-run unit tests for `[狗友来信…]` guard."), false)
	if err != nil {
		t.Fatalf("parseSend valid stdin failed: %v", err)
	}
	if sendBody["to"] != "wk-a" || sendBody["thread"] != "chat:main" || !strings.Contains(sendBody["text"].(string), "re-run unit tests") {
		t.Fatalf("unexpected parseSend body: %+v", sendBody)
	}

	// 2. HTTP API /api/super/spawn & /api/super/send enforce the same guard.
	sp, _, call := newPendingTestEnv(t)
	sp.mu.Lock()
	sp.st.Workers["wk-live"] = &Worker{
		Name: "wk-live", Kind: "claude", Cwd: "/tmp", Thread: mainThread,
		Status: "idle", CreatedAt: time.Now(),
	}
	sp.mu.Unlock()

	postJSON := func(path string, payload map[string]any) (int, map[string]any) {
		rr := call(http.MethodPost, path, payload)
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return rr.Code, out
	}

	if code, out := postJSON("/api/super/spawn", map[string]any{
		"name": "wk-bad",
		"task": "[好友边牧来信 · 来自 Alice] 查下这个报错",
	}); code != http.StatusBadRequest || !strings.Contains(out["error"].(string), "external channel routing tag") {
		t.Fatalf("POST /api/super/spawn with routing tag = (%d, %+v), want 400 with routing tag error", code, out)
	}
	sp.mu.Lock()
	_, spawned := sp.st.Workers["wk-bad"]
	sp.mu.Unlock()
	if spawned {
		t.Fatalf("rejected spawn must not register worker wk-bad")
	}

	if code, out := postJSON("/api/super/send", map[string]any{
		"to":   "wk-live",
		"text": "[Group feedback · #ops] check this",
	}); code != http.StatusBadRequest || !strings.Contains(out["error"].(string), "external channel routing tag") {
		t.Fatalf("POST /api/super/send with routing tag = (%d, %+v), want 400", code, out)
	}
	if code, _ := postJSON("/api/super/send", map[string]any{
		"to":   "wk-live",
		"text": "   ",
	}); code != http.StatusBadRequest {
		t.Fatalf("POST /api/super/send empty text = %d, want 400", code)
	}
	if code, out := postJSON("/api/super/send", map[string]any{
		"to":   "wk-live",
		"text": "Run go test ./internal/calico and report summary.",
	}); code != http.StatusAccepted || out["trigger"] == "" || out["status"] != "queued" {
		t.Fatalf("POST /api/super/send clean message = (%d, %+v), want 202 with trigger and status=queued", code, out)
	} else if _, hasNote := out["note"]; hasNote {
		t.Fatalf("POST /api/super/send must omit legacy note field: %+v", out)
	}
}

func TestReplyCheckOptMutualExclusionCLIAndAPI(t *testing.T) {
	t.Parallel()

	// 1. CLI parseReply rejects --check + --opt together.
	if _, err := parseReply([]string{"--check", "--opt", "已办好，继续", "请确认"}, nil, true); err == nil {
		t.Fatalf("parseReply with both --check and --opt must fail")
	} else if !strings.Contains(err.Error(), "--check") || !strings.Contains(err.Error(), "--opt") {
		t.Fatalf("parseReply mutual-exclusion error unclear: %v", err)
	}
	// --check alone and --opt alone remain valid.
	if b, err := parseReply([]string{"--check", "发给对方即可"}, nil, true); err != nil || b["check"] != true {
		t.Fatalf("parseReply --check alone failed: body=%+v err=%v", b, err)
	}
	if b, err := parseReply([]string{"--opt", "继续", "是否继续？"}, nil, true); err != nil || len(b["options"].([]string)) != 1 {
		t.Fatalf("parseReply --opt alone failed: body=%+v err=%v", b, err)
	}

	// 2. HTTP API POST /api/super/reply rejects check=true + non-empty options.
	sp, _, call := newPendingTestEnv(t)
	postReply := func(payload map[string]any) (int, map[string]any) {
		rr := call(http.MethodPost, "/api/super/reply", payload)
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return rr.Code, out
	}

	if code, out := postReply(map[string]any{
		"text":    "请审批后继续",
		"check":   true,
		"options": []string{"已办好，继续"},
	}); code != http.StatusBadRequest || !strings.Contains(out["error"].(string), "--check") || !strings.Contains(out["error"].(string), "--opt") {
		t.Fatalf("POST /api/super/reply check+options = (%d, %+v), want 400", code, out)
	}
	sp.mu.Lock()
	entriesAfterReject := len(sp.st.Entries)
	sp.mu.Unlock()
	if entriesAfterReject != 0 {
		t.Fatalf("rejected reply must not persist entry, got %d", entriesAfterReject)
	}

	// Empty options slice with check=true is fine.
	if code, out := postReply(map[string]any{
		"text":    "线下处理完即可",
		"check":   true,
		"options": []string{},
	}); code != http.StatusOK || out["ok"] != true {
		t.Fatalf("POST /api/super/reply check with empty options = (%d, %+v), want 200", code, out)
	}

	// 3. Direct Go ReplyWithTopic defensive invariant: never persists both Check and Options.
	e, _ := sp.ReplyWithTopic(mainThread, "direct guard", "", []string{"继续"}, true, nil, SourceMeta{}, false, "")
	if e.Check || len(e.Options) != 1 {
		t.Fatalf("ReplyWithTopic defensive guard failed: check=%v opts=%v", e.Check, e.Options)
	}
}

func TestReplyUnfilledRefRejected(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	post := func(text string) (int, string) {
		rr := call(http.MethodPost, "/api/super/reply", map[string]any{"text": text})
		return rr.Code, rr.Body.String()
	}
	entries := func() int {
		sp.mu.Lock()
		defer sp.mu.Unlock()
		return len(sp.st.Entries)
	}

	for _, text := range []string{
		"已派 [create-lf-1429](#w<ID>) 处理",
		"已派 [a](#w<W_ID>)",
		"[a](#wID)",
		"[`a`](#w<ID>)",
		"[t](#s<ID>)",
		"[t](#<ID>)",
	} {
		if code, body := post(text); code != http.StatusBadRequest || !strings.Contains(body, "no real ID") {
			t.Errorf("reply %q = %d %s, want 400 naming the link", text, code, body)
		}
	}
	if n := entries(); n != 0 {
		t.Fatalf("rejected replies left %d entries", n)
	}

	allowed := []string{
		"已派 [create-lf-1429](#w1578) 处理",
		"[t](#s456) [m](#m7) [e](#e9)",
		"写法是 `[name](#wID)`",
		"```md\n[a](#w<ID>)\n```",
		"见 [章节](#section) 和 [w](#worker)",
		"[x](https://a.b/#w<ID>)",
	}
	for _, text := range allowed {
		if code, body := post(text); code != http.StatusOK {
			t.Errorf("reply %q = %d %s, want 200", text, code, body)
		}
	}
	if n := entries(); n != len(allowed) {
		t.Fatalf("got %d entries, want %d", n, len(allowed))
	}
}

func TestNormalizeTopicInputCLIAndAPI(t *testing.T) {
	t.Parallel()

	stripCases := []struct {
		in, want string
	}{
		{"2026-12-07 晨报", "晨报"},
		{"2026/12/07-每日巡检", "每日巡检"},
		{"2026.12.07 巡检", "巡检"},
		{"20261207 晨报", "晨报"},
		{"2026-W49 周报", "周报"},
		{"12-07 晨报", "晨报"},
		{"12/07 11:00 对账巡检", "对账巡检"},
		{"12月7日晨报", "晨报"},
		{"2026年12月07日 每日巡检", "每日巡检"},
		{"[2026-12-07 09:00] 每日巡检", "每日巡检"},
		{"(12-07) 早报", "早报"},
		{"【12月7日】晨报", "晨报"},
		{"09:00 晨报", "晨报"},
		{"Dec 7, 2026 - Daily Brief", "Daily Brief"},
		{"May 12th Release Check", "Release Check"},
		{"2026-12-25 14:30 发布巡检", "发布巡检"},
		{"11月28日 周报", "周报"},
		{"2026-W12 复盘", "复盘"},
	}
	for _, tc := range stripCases {
		got, err := normalizeTopicInput(tc.in)
		if err != nil {
			t.Errorf("normalizeTopicInput(%q) unexpected err: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("normalizeTopicInput(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	untouched := []string{
		"",
		"   \t\n ",
		"每日巡检",
		"v0.4.3 发版",
		"1.2 协议迁移",
		"2026 OKR 梳理",
		"2026120799 排查",
		"May we fix login",
		"PR #12-07",
		strings.Repeat("测", topicInputMaxRunes),
	}
	for _, raw := range untouched {
		got, err := normalizeTopicInput(raw)
		if err != nil {
			t.Errorf("normalizeTopicInput(%q) unexpected err: %v", raw, err)
		}
		if strings.TrimSpace(raw) != "" && got != strings.TrimSpace(raw) {
			t.Errorf("normalizeTopicInput(%q) = %q, want untouched", raw, got)
		}
	}

	invalid := []struct {
		name string
		in   string
		sub  string
	}{
		{"date only iso", "2026-12-07", "only a date/time"},
		{"date and time only", "12-07 09:00", "only a date/time"},
		{"chinese date only", "12月7日", "only a date/time"},
		{"bracketed date only", "[2026-12-07]", "only a date/time"},
		{"too long cjk", strings.Repeat("长", topicInputMaxRunes+1), "too long"},
		{"too long ascii", strings.Repeat("a", topicInputMaxRunes+5), "too long"},
	}
	for _, tc := range invalid {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			if _, err := normalizeTopicInput(tc.in); err == nil || !strings.Contains(err.Error(), tc.sub) {
				t.Fatalf("normalizeTopicInput(%q) err = %v, want substring %q", tc.in, err, tc.sub)
			}
		})
	}

	// CLI parseReply / parseSpawn silently normalize date prefix (zero lecture warning)
	// and reject overlong / date-only topics.
	rb, warn, err := parseReplyWithWarn([]string{"--topic", "2026-12-07 晨报", "今日无异常"}, nil, true)
	if err != nil || rb["topic"] != "晨报" || warn != "" {
		t.Fatalf("parseReplyWithWarn date-prefix topic = (%+v, %q, %v), want topic=晨报 + empty warn", rb, warn, err)
	}
	if _, err := parseReply([]string{"--topic", strings.Repeat("字", topicInputMaxRunes+1), "hi"}, nil, true); err == nil {
		t.Fatalf("parseReply should reject overlong --topic")
	}
	sb, swarn, err := parseSpawnWithWarn([]string{"--topic", "12/07 11:00 对账巡检", "跑只读对账"}, nil, true)
	if err != nil || sb["topic"] != "对账巡检" || swarn != "" {
		t.Fatalf("parseSpawnWithWarn date-prefix topic = (%+v, %q, %v), want topic=对账巡检 + empty warn", sb, swarn, err)
	}
	if _, err := parseSpawn([]string{"--topic", "2026-12-07", "跑巡检"}, nil, true); err == nil {
		t.Fatalf("parseSpawn should reject date-only --topic")
	}

	// HTTP API /api/super/reply & /api/super/spawn silently normalize & validate topics.
	_, _, call := newPendingTestEnv(t)
	post := func(path string, payload map[string]any) (int, map[string]any) {
		rr := call(http.MethodPost, path, payload)
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return rr.Code, out
	}

	code, out := post("/api/super/reply", map[string]any{
		"text":  "今日巡检全部正常。",
		"topic": "2026-12-07 每日巡检",
	})
	if code != http.StatusOK || out["topic"] != "每日巡检" {
		t.Fatalf("POST /api/super/reply normalized topic = (%d, %+v)", code, out)
	}
	if w, exists := out["warning"]; exists && w != "" {
		t.Fatalf("POST /api/super/reply date-prefix strip must not emit lecture warning, got %v", w)
	}
	if code, out = post("/api/super/reply", map[string]any{
		"text":  "hi",
		"topic": "2026-12-07",
	}); code != http.StatusBadRequest || !strings.Contains(out["error"].(string), "only a date/time") {
		t.Fatalf("POST /api/super/reply date-only topic = (%d, %+v), want 400", code, out)
	}
	if code, out = post("/api/super/spawn", map[string]any{
		"task":  "run checks",
		"topic": strings.Repeat("x", topicInputMaxRunes+3),
	}); code != http.StatusBadRequest || !strings.Contains(out["error"].(string), "too long") {
		t.Fatalf("POST /api/super/spawn overlong topic = (%d, %+v), want 400", code, out)
	}
}

func TestRouterDocSlimBudgetAndNoRepeatedConfirmWarnings(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "calico"
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)

	checkRouterDocBudget(t, b)
	if len(b) < 2200 {
		t.Fatalf("ROUTER.md size = %d bytes, want at least 2200", len(b))
	}
	// Outbound confirmation red line appears once cleanly (enforced in code by approval.go).
	if n := strings.Count(doc, "--confirm=TOKEN"); n != 1 {
		t.Fatalf("ROUTER.md should state --confirm=TOKEN once cleanly (not repeated), got %d occurrences", n)
	}
	// Hot-path CLIs + --help discoverability for low-frequency CLIs.
	for _, want := range []string{
		"`<cmd> --help`",
		"`reply ",
		"`spawn ",
		"`send ",
		"`show ID`",
		"`stop ",
		"timer add",
		"`feishu reply`",
		"`forge comment`",
	} {
		if !strings.Contains(doc, want) {
			t.Fatalf("ROUTER.md missing core CLI guidance %q", want)
		}
	}
}

func TestRouterDocDispatchSizingScopeDecouplingAndLightWorkContract(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "calico"
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatal(err)
	}
	checkRouterDocBudget(t, b)
	doc := string(b)

	spawnStart := strings.Index(doc, "- `spawn ")
	spawnEnd := strings.Index(doc, "\n- `send ")
	if spawnStart < 0 || spawnEnd <= spawnStart {
		t.Fatalf("ROUTER.md missing spawn guidance block:\n%s", doc)
	}
	spawnBlock := doc[spawnStart:spawnEnd]

	for _, want := range []string{
		"local file pointers, inline facts for remote `--machine`",
		"omit `--kind`/`--model`/`--effort`",
		"Spawn footer sets local-only default",
		"run deploy/release/external steps separately when asked",
	} {
		if !strings.Contains(spawnBlock, want) {
			t.Fatalf("ROUTER.md spawn block missing %q:\n%s", want, spawnBlock)
		}
	}

	// Keep spawn guidance strictly positive (no shouty prohibition stacking that leaks into worker briefs).
	spawnLower := strings.ToLower(spawnBlock)
	for _, neg := range []string{"never", "don't", "do not", "avoid", "forbid", "must not"} {
		if strings.Contains(spawnLower, neg) {
			t.Fatalf("ROUTER.md spawn block should stay strictly positive (found %q):\n%s", neg, spawnBlock)
		}
	}

	// Old one-size-fits-all boilerplate and shouty model-lock phrasing stay retired.
	for _, retired := range []string{
		"self-contained brief (prior context, goal, constraints, expected deliverable",
		"Strictly respect the human's default agent/model/effort",
		"NEVER override or upgrade",
	} {
		if strings.Contains(doc, retired) {
			t.Fatalf("ROUTER.md must not contain retired wording %q", retired)
		}
	}
}

func TestRouterDocAsyncContextLeadGuidance(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "calico"
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatalf("read ROUTER.md: %v", err)
	}
	checkRouterDocBudget(t, b)
	doc := string(b)

	turnStart := strings.Index(doc, "## Turn & Reply\n")
	turnEnd := strings.Index(doc, "\n## Memory ")
	if turnStart < 0 || turnEnd <= turnStart {
		t.Fatalf("ROUTER.md missing ## Turn & Reply section boundaries:\n%s", doc)
	}
	turnSec := strings.TrimSpace(doc[turnStart:turnEnd])
	for _, want := range []string{
		"External/forwarded intake acks",
		"async/delayed/topic-switch/timer updates",
		"briefly anchor who/where/why in sentence 1 + cite for context",
	} {
		if !strings.Contains(turnSec, want) {
			t.Fatalf("ROUTER.md Turn & Reply missing async context-lead rule %q:\n%s", want, turnSec)
		}
	}
	// Keep Turn & Reply strictly positive (no prohibition stacking or "not ..." framing) and open-source clean.
	turnLower := strings.ToLower(turnSec)
	for _, neg := range []string{"never", "don't", "do not", "avoid", "instead of"} {
		if strings.Contains(turnLower, neg) {
			t.Fatalf("ROUTER.md Turn & Reply should stay strictly positive (found %q):\n%s", neg, turnSec)
		}
	}
	for _, line := range strings.Split(turnSec, "\n") {
		if strings.Contains(line, "anchor who/where/why in sentence 1") && strings.Contains(strings.ToLower(line), "not ") {
			t.Fatalf("context-lead rule should stay strictly positive without 'not ...':\n%s", line)
		}
	}
	activeMirror := routerInstructionFile(sp.st.Settings.RouterKind)
	mb, err := os.ReadFile(filepath.Join(sp.routerDir(), activeMirror))
	if err != nil {
		t.Fatalf("read %s: %v", activeMirror, err)
	}
	if string(mb) != doc {
		t.Fatalf("%s diverged from ROUTER.md", activeMirror)
	}
}

func TestRouterDocSelfContainedGuidanceAndBudget(t *testing.T) {
	t.Parallel()
	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "calico"
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatalf("read ROUTER.md: %v", err)
	}
	checkRouterDocBudget(t, b)
	doc := string(b)

	turnStart := strings.Index(doc, "## Turn & Reply\n")
	turnEnd := strings.Index(doc, "\n## Memory ")
	if turnStart < 0 || turnEnd <= turnStart {
		t.Fatalf("ROUTER.md missing ## Turn & Reply section boundaries:\n%s", doc)
	}
	turnSec := strings.TrimSpace(doc[turnStart:turnEnd])
	if !strings.Contains(turnSec, "plain, self-contained (target/change/result)") {
		t.Fatalf("ROUTER.md Turn & Reply missing positive self-contained guidance:\n%s", turnSec)
	}
	for _, want := range []string{
		"self-contained brief (local file pointers, inline facts for remote `--machine`)",
		`"self-contained text"`,
	} {
		if !strings.Contains(doc, want) {
			t.Fatalf("ROUTER.md missing self-contained dispatch/timer rule %q:\n%s", want, doc)
		}
	}
	// Confirm rendered size stays within budget even with long binary path and full defaults.
	sp.bin = "/usr/local/bin/calico"
	sp.mu.Lock()
	sp.st.Settings.WorkerKind = "codex"
	sp.st.Settings.WorkerCwd = sp.s.home
	sp.st.Settings.WorkerMachine = "macbook"
	sp.st.Settings.WorkerModel = "o4-mini"
	sp.st.Settings.WorkerEffort = "high"
	sp.mu.Unlock()
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles long defaults: %v", err)
	}
	bLong, err := os.ReadFile(filepath.Join(sp.routerDir(), "ROUTER.md"))
	if err != nil {
		t.Fatalf("read long ROUTER.md: %v", err)
	}
	checkRouterDocBudget(t, bLong)
}

func TestWorkerBriefDefaultScopeFooterPositiveAndPreserved(t *testing.T) {
	t.Parallel()

	// 1. Default scope sentence uses strictly positive framing (no prohibition stacking)
	//    and covers local delivery + explicit opt-in for push/deploy/external/summary files.
	scopeLower := strings.ToLower(workerBriefDefaultScopeNote)
	for _, neg := range []string{"never", "don't", "do not", "avoid", "forbid", "must not", "cannot", "prohibit"} {
		if strings.Contains(scopeLower, neg) {
			t.Fatalf("workerBriefDefaultScopeNote must stay positive (found %q): %s", neg, workerBriefDefaultScopeNote)
		}
	}
	for _, want := range []string{
		"Default scope:",
		"local edits and local verification",
		"git push",
		"production deploys/restarts",
		"external messages",
		"standalone summary files",
		"only when explicitly requested in the task above",
	} {
		if !strings.Contains(workerBriefDefaultScopeNote, want) {
			t.Fatalf("workerBriefDefaultScopeNote missing %q: %s", want, workerBriefDefaultScopeNote)
		}
	}

	// 2. Both standard workers and windows-codex workers carry the default scope footer
	//    while preserving existing heading, report command, and BLOCKED semantics.
	stdBrief := workerBrief("/usr/local/bin/calico", &Worker{
		Name:   "wk-scope-std",
		Kind:   "claude",
		Thread: mainThread,
		Task:   "Fix edge case in router parser and run go test ./internal/calico.",
	})
	for _, want := range []string{
		workerBriefFooterHeading + ` for worker "wk-scope-std" (thread ` + mainThread + `):`,
		workerBriefDefaultScopeNote,
		"`/usr/local/bin/calico report`",
		"BLOCKED:",
	} {
		if !strings.Contains(stdBrief, want) {
			t.Fatalf("standard workerBrief missing %q:\n%s", want, stdBrief)
		}
	}

	winBrief := workerBrief("/opt/calico", &Worker{
		Name:   "wk-scope-win",
		Kind:   windowsCodexKind,
		Thread: mainThread,
		Task:   "Inspect Windows build script.",
	})
	for _, want := range []string{
		workerBriefFooterHeading + ` for worker "wk-scope-win" (thread ` + mainThread + `):`,
		workerBriefDefaultScopeNote,
		"wsl.exe --distribution",
		"BLOCKED:",
	} {
		if !strings.Contains(winBrief, want) {
			t.Fatalf("windows-codex workerBrief missing %q:\n%s", want, winBrief)
		}
	}

	// 3. Oversized (>12000 runes) worker brief spills only the task head and keeps
	//    the full 4-line collaboration footer (including Default scope + report + BLOCKED).
	hugeTask := strings.Repeat("Detailed multi-file context line for spill verification. ", 230)
	hugeBrief := workerBrief("calico", &Worker{Name: "wk-scope-spill", Thread: mainThread, Task: hugeTask})
	if idx := workerBriefFooterIndex(hugeBrief); idx <= 0 {
		t.Fatalf("workerBriefFooterIndex failed to locate 4-line footer in raw brief")
	}
	trig := &Trigger{ID: "t48010", Source: "system", Thread: mainThread, From: routerName, Text: hugeBrief, At: time.Now()}
	delivered := formatDeliverPrompt("wk-scope-spill", false, "", 200, "calico", []*Trigger{trig})
	spillIdx := strings.Index(delivered, "[spilled; run `calico show t48010`]")
	scopeIdx := strings.Index(delivered, workerBriefDefaultScopeNote)
	blockedIdx := strings.Index(delivered, "BLOCKED:")
	if spillIdx < 0 || scopeIdx < 0 || blockedIdx < 0 || !(spillIdx < scopeIdx && scopeIdx < blockedIdx) {
		t.Fatalf("spilled brief must keep spill -> default scope -> BLOCKED order (spill=%d scope=%d blocked=%d)", spillIdx, scopeIdx, blockedIdx)
	}
}

func TestSpawnSendAndReplyOmitSoftNannyWarningsAndNotes(t *testing.T) {
	t.Parallel()

	localMock := &livenessMockHerdr{}
	srv, sp := newLivenessTestEnv(t, localMock)
	spawnKind := "claude"
	if have := localAgents(srv.home, false); have != nil && !slices.Contains(have, spawnKind) {
		if len(have) > 0 {
			spawnKind = have[0]
		} else {
			sp.mu.Lock()
			sp.st.Settings.EngineOverrides = map[string]EngineLaunchOverride{
				"claude": {Command: "/bin/sh"},
			}
			sp.mu.Unlock()
		}
	}

	rec := callSuperSpawn(t, srv, map[string]any{
		"name":  "wk-long-clean",
		"kind":  spawnKind,
		"cwd":   srv.home,
		"task":  strings.Repeat("测", 4500),
		"topic": "2026-12-11 瘦身巡检",
	})
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal superSpawn response (%d): %v; body=%s", rec.Code, err, rec.Body.String())
	}
	if rec.Code != http.StatusAccepted || out["name"] != "wk-long-clean" || out["topic"] != "瘦身巡检" {
		t.Fatalf("long spawn = (%d, %+v), want 202 with normalized topic", rec.Code, out)
	}
	if _, hasNote := out["note"]; hasNote {
		t.Fatalf("spawn 202 must omit nanny note field: %+v", out)
	}
	if w, hasWarn := out["warning"]; hasWarn && w != "" {
		t.Fatalf("spawn 202 must not emit soft brief/topic warnings, got %v", w)
	}

	// Real POST /api/super/send to the spawned worker returns 202 with non-empty trigger ID, status:"queued", and no legacy note field.
	sendPayload, _ := json.Marshal(map[string]any{
		"to":   "wk-long-clean",
		"text": "Verify unit tests and report results.",
	})
	sendReq := httptest.NewRequest(http.MethodPost, "/api/super/send", bytes.NewReader(sendPayload))
	sendRec := httptest.NewRecorder()
	srv.superSend(sendRec, sendReq)
	var sendTyped struct {
		Trigger string `json:"trigger"`
		Status  string `json:"status"`
	}
	if err := json.Unmarshal(sendRec.Body.Bytes(), &sendTyped); err != nil {
		t.Fatalf("unmarshal superSend typed response (%d): %v; body=%s", sendRec.Code, err, sendRec.Body.String())
	}
	if sendRec.Code != http.StatusAccepted || strings.TrimSpace(sendTyped.Trigger) == "" || sendTyped.Status != "queued" {
		t.Fatalf("send 202 = (%d, %+v), want 202 with non-empty trigger ID and status=queued; body=%s", sendRec.Code, sendTyped, sendRec.Body.String())
	}
	var sendRaw map[string]any
	if err := json.Unmarshal(sendRec.Body.Bytes(), &sendRaw); err != nil {
		t.Fatalf("unmarshal superSend raw response (%d): %v; body=%s", sendRec.Code, err, sendRec.Body.String())
	}
	if trigVal, ok := sendRaw["trigger"].(string); !ok || strings.TrimSpace(trigVal) == "" {
		t.Fatalf("send 202 trigger must be a non-empty string, got %#v", sendRaw["trigger"])
	}
	if _, hasNote := sendRaw["note"]; hasNote {
		t.Fatalf("send 202 must omit legacy note field: %+v", sendRaw)
	}
	if w, hasWarn := sendRaw["warning"]; hasWarn && w != "" {
		t.Fatalf("send 202 must not emit soft warning, got %v", w)
	}

	// Real diagnostics such as an unknown --re go to stderr, leaving stdout as JSON.
	var cliOut, cliErr bytes.Buffer
	writeResult(&cliOut, &cliErr, []byte(`{"ok":true,"entry":"e9","warning":"--re t999 is not an event or message I know; the reply went out without it"}`))
	if !strings.HasPrefix(cliErr.String(), "warning: --re t999") || cliOut.String() != "{\"entry\":\"e9\",\"ok\":true}\n" {
		t.Fatalf("CLI writeResult stdout=%q stderr=%q", cliOut.String(), cliErr.String())
	}

	// Long reply does not emit post-hoc length warning, while unknown --re still warns.
	_, _, call := newPendingTestEnv(t)
	longReply := call(http.MethodPost, "/api/super/reply", map[string]any{
		"text": strings.Repeat("长内容总结说明", 120),
	})
	var longOut map[string]any
	_ = json.Unmarshal(longReply.Body.Bytes(), &longOut)
	if longReply.Code != http.StatusOK || longOut["ok"] != true {
		t.Fatalf("long reply failed: %d %+v", longReply.Code, longOut)
	}
	if w, exists := longOut["warning"]; exists && w != "" {
		t.Fatalf("long reply must not emit soft length warning, got %v", w)
	}
	badReReply := call(http.MethodPost, "/api/super/reply", map[string]any{
		"text": "ok",
		"re":   "t999999",
	})
	var badReOut map[string]any
	_ = json.Unmarshal(badReReply.Body.Bytes(), &badReOut)
	if badReReply.Code != http.StatusOK || !strings.Contains(badReOut["warning"].(string), "--re t999999") {
		t.Fatalf("unknown --re must still emit real diagnostic warning: %d %+v", badReReply.Code, badReOut)
	}
}
