package calico

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/bibibox/calico/internal/gitforge"
)

func TestTasksIndexGenerationUpFrontAndExclusions(t *testing.T) {
	t.Parallel()
	sp, _, call := newPendingTestEnv(t)
	sp.ensureMemory()
	memDir := sp.memDir()

	// Empty state: tasks/index.md exists with "(no open tasks)", openTasks() is empty,
	// and morning/weekly/stale/proactive gates + notebook do NOT mistake index.md for an open task.
	idxPath := filepath.Join(memDir, "tasks", tasksIndexFile)
	idxEmpty, err := os.ReadFile(idxPath)
	if err != nil {
		t.Fatalf("read initial tasks/index.md: %v", err)
	}
	if !strings.Contains(string(idxEmpty), "(no open tasks)") {
		t.Fatalf("unexpected empty tasks/index.md:\n%s", string(idxEmpty))
	}
	if got := sp.openTasks(); len(got) != 0 {
		t.Fatalf("openTasks() must exclude index.md, got %v", got)
	}
	now := time.Now()
	if sig := sp.evalMorningBriefGate(now, time.Time{}); sig.Fired {
		t.Fatalf("empty tasks/ with index.md must not fire morning brief gate: %+v", sig)
	}
	if sig := sp.evalWeeklyReviewGate(now); sig.Fired {
		t.Fatalf("empty tasks/ with index.md must not fire weekly review gate: %+v", sig)
	}
	if sig := sp.evalStaleFollowGate(now); sig.Fired {
		t.Fatalf("empty tasks/ with index.md must not fire stale follow gate: %+v", sig)
	}
	nbRec := call("GET", "/api/super/notebook", nil)
	if nbRec.Code != 200 {
		t.Fatalf("GET /api/super/notebook = %d", nbRec.Code)
	}
	var nb notebookView
	if err := json.Unmarshal(nbRec.Body.Bytes(), &nb); err != nil {
		t.Fatal(err)
	}
	if len(nb.Tasks) != 0 {
		t.Fatalf("notebook must exclude tasks/index.md, got %+v", nb.Tasks)
	}

	// Seed live worker + timer + ended worker in hub state, plus two open task files.
	sp.mu.Lock()
	sp.st.Workers["wk-oauth"] = &Worker{Name: "wk-oauth", Status: "working", Thread: mainThread, CreatedAt: now}
	sp.st.Workers["wk-dead"] = &Worker{Name: "wk-dead", Status: "ended", Ended: true, Thread: mainThread, CreatedAt: now}
	sp.st.Timers = append(sp.st.Timers,
		&Timer{ID: "m42", Spec: "in 30m", Text: "check staging", Enabled: true, NextRun: now.Add(30 * time.Minute)},
		&Timer{ID: "m99", Spec: "in 10m", Text: "disabled", Enabled: false},
	)
	sp.mu.Unlock()

	longGoal := "将 OAuth2 刷新令牌升级为 PKCE 强绑定机制并覆盖桌面与移动端双通道自动轮换场景验证 | " + strings.Repeat("含边界回归与灰度开关兜底验证", 8)
	task1 := strings.Join([]string{
		"# OAuth Upgrade",
		"- **Goal**: " + longGoal,
		"- Mentions live wk-oauth, ended wk-dead, active timer m42, and disabled m99.",
		"- **Next**: 等待预发冒烟 | 验证刷新回退",
	}, "\n") + "\n"
	task2 := strings.Join([]string{
		"# Peer Schema Sync",
		"- **Thread**: peer:sam:schema-v2",
		"- [x] 核对字段兼容性",
		"- [ ] 等对方确认切流窗口",
	}, "\n") + "\n"

	if err := os.WriteFile(filepath.Join(memDir, "tasks", "oauth-pkce.md"), []byte(task1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(memDir, "tasks", "peer-sync.md"), []byte(task2), 0o600); err != nil {
		t.Fatal(err)
	}
	sp.writeTasksIndex()

	idxBytes, err := os.ReadFile(idxPath)
	if err != nil {
		t.Fatal(err)
	}
	idxText := string(idxBytes)
	var rows []string
	for _, line := range strings.Split(idxText, "\n") {
		if strings.HasPrefix(line, "- ") {
			rows = append(rows, strings.TrimPrefix(line, "- "))
		}
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 index rows, got %d:\n%s", len(rows), idxText)
	}

	// Row 1: oauth-pkce -> Goal strictly <= 120 runes, '|' inside fields sanitized to '/',
	// live worker:wk-oauth & enabled timer:m42 captured, ended wk-dead & disabled m99 omitted.
	cols1 := strings.Split(rows[0], " | ")
	if len(cols1) != 4 {
		t.Fatalf("row 0 must have 4 pipe-separated columns, got %d: %q", len(cols1), rows[0])
	}
	if cols1[0] != "oauth-pkce" {
		t.Fatalf("row 0 slug = %q, want oauth-pkce", cols1[0])
	}
	if nRunes := utf8.RuneCountInString(cols1[1]); nRunes > taskIndexGoalRunes || !strings.HasSuffix(cols1[1], "…") {
		t.Fatalf("row 0 goal runes = %d (want <=%d with ellipsis): %q", nRunes, taskIndexGoalRunes, cols1[1])
	}
	if !strings.Contains(cols1[2], "worker:wk-oauth") || !strings.Contains(cols1[2], "timer:m42") {
		t.Fatalf("row 0 pointers missing live worker/timer: %q", cols1[2])
	}
	if strings.Contains(cols1[2], "wk-dead") || strings.Contains(cols1[2], "m99") {
		t.Fatalf("row 0 pointers must omit ended worker and disabled timer: %q", cols1[2])
	}
	if cols1[3] != "等待预发冒烟 / 验证刷新回退" {
		t.Fatalf("row 0 next = %q, want pipe-sanitized next step", cols1[3])
	}

	// Row 2: peer-sync -> falls back to H1 Goal, non-main thread pointer, and first unchecked checkbox as Next.
	cols2 := strings.Split(rows[1], " | ")
	if len(cols2) != 4 || cols2[0] != "peer-sync" || cols2[1] != "Peer Schema Sync" || cols2[2] != "thread:peer:sam:schema-v2" || cols2[3] != "等对方确认切流窗口" {
		t.Fatalf("unexpected row 1 columns: %#v", cols2)
	}

	// Idempotency: calling writeTasksIndex() again when unchanged preserves mtime.
	fi1, err := os.Stat(idxPath)
	if err != nil {
		t.Fatal(err)
	}
	sp.writeTasksIndex()
	fi2, err := os.Stat(idxPath)
	if err != nil {
		t.Fatal(err)
	}
	if !fi1.ModTime().Equal(fi2.ModTime()) {
		t.Fatalf("unchanged writeTasksIndex should not rewrite file mtime (%v vs %v)", fi1.ModTime(), fi2.ModTime())
	}

	// upFrontSize counts instructions.md + notes/index.md + tasks/index.md ONLY (never task bodies).
	insStat, _ := os.Stat(filepath.Join(memDir, "instructions.md"))
	nIdxStat, _ := os.Stat(filepath.Join(memDir, "notes", "index.md"))
	wantUpFront := insStat.Size() + nIdxStat.Size() + fi2.Size()
	if got := sp.upFrontSize(); got != wantUpFront {
		t.Fatalf("upFrontSize() = %d, want %d (must exclude individual task bodies)", got, wantUpFront)
	}

	// sessionStart loads tasks/index.md and does NOT list oauth-pkce.md / peer-sync.md for eager reading.
	start := sp.sessionStart()
	if !strings.Contains(start, "memory/tasks/index.md") || !strings.Contains(start, "2 open task(s) indexed") {
		t.Fatalf("sessionStart missing tasks/index.md guidance:\n%s", start)
	}
	if strings.Contains(start, "oauth-pkce.md") || strings.Contains(start, "peer-sync.md") {
		t.Fatalf("sessionStart must not eagerly list open task filenames:\n%s", start)
	}

	// superSaveMemory rejects direct edits to tasks/index.md (400) and refreshes tasks/index.md on task save.
	if bad := call("POST", "/api/super/memory", map[string]any{"path": "tasks/index.md", "text": "# manual"}); bad.Code != 400 {
		t.Fatalf("editing tasks/index.md expected 400, got %d: %s", bad.Code, bad.Body.String())
	}
	if okRec := call("POST", "/api/super/memory", map[string]any{"path": "tasks/new-job.md", "text": "# Ship v3\n- Next: tag release\n"}); okRec.Code != 200 {
		t.Fatalf("saving tasks/new-job.md failed: %d %s", okRec.Code, okRec.Body.String())
	}
	updatedIdx, _ := os.ReadFile(idxPath)
	if !strings.Contains(string(updatedIdx), "- new-job | Ship v3 | - | tag release") {
		t.Fatalf("saving tasks/new-job.md must auto-refresh tasks/index.md:\n%s", string(updatedIdx))
	}
}

func TestPromptsRulesAndMemoryVolumeGuardrails(t *testing.T) {
	sp, _, _ := newPendingTestEnv(t)
	sp.bin = "calico"
	sp.ensureMemory()
	if err := sp.writeRouterFiles(); err != nil {
		t.Fatalf("writeRouterFiles: %v", err)
	}

	// 1) handoverPrompt contract (slim pointer referencing ROUTER.md rules).
	hp := sp.handoverPrompt(ctxUsage{Used: 120000, Window: 200000})
	for _, want := range []string{
		"[calico] Handover.",
		"standing rules/prefs",
		"instructions.md",
		"ROUTER.md",
		"tasks/done/",
		"when in doubt, keep open",
	} {
		if !strings.Contains(hp, want) {
			t.Fatalf("handoverPrompt missing %q:\n%s", want, hp)
		}
	}
	if len(hp) > 512 {
		t.Fatalf("handoverPrompt exceeded 512 byte budget: %d\n%s", len(hp), hp)
	}

	// 3) dreamPrompt contract: lean tasks & hygiene strictly in dreams/ (never in memory/tasks/).
	dp := renderDreamPrompt("2026-12-04-0400", "calico", upFrontBudget>>10, "", false)
	for _, want := range []string{
		"Slim open tasks over 4 KB to at most 3 KB",
		"notes/archive/<topic>-history.md",
		"Record hygiene in `dreams/2026-12-04-0400.md`",
	} {
		if !strings.Contains(dp, want) {
			t.Fatalf("dreamPrompt missing %q:\n%s", want, dp)
		}
	}
	if strings.Contains(dp, "leave a short reminder in `memory/` (an open task") {
		t.Fatalf("dreamPrompt must not tell Dream to write hygiene reminders into tasks/")
	}

	// 4) P1-3: finishHandover & finishDream audit + Dream journal volume line + sessionStart 1x budget & named files.
	memDir := sp.memDir()
	mustWrite := func(rel, body string) {
		p := filepath.Join(memDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Seed oversized open task (name intentionally contains "todo-error" to verify dreamAttentionLines skips stats line!)
	// and oversized main note (>16 KB), while archive note >16 KB is ignored.
	mustWrite("instructions.md", "# Rules\n"+strings.Repeat("- concise standing rule line for testing\n", 620)) // >24 KB
	mustWrite("tasks/todo-error-oversized.md", "# Oversized Task\n"+strings.Repeat("step log line\n", 320))     // >4 KB
	mustWrite("notes/big-topic.md", "# Big Note\n"+strings.Repeat("active reference line\n", 800))              // >16 KB
	mustWrite("notes/archive/big-topic-history.md", "# Cold History\n"+strings.Repeat("old run\n", 2500))       // >16 KB allowed in archive/

	rep := sp.auditMemoryBudget()
	if !rep.HasViolations() || rep.UpFrontBytes <= upFrontBudget {
		t.Fatalf("expected up-front violation (>24 KB), got %+v", rep)
	}
	if len(rep.Oversized) != 2 {
		t.Fatalf("expected exactly 2 oversized files (1 task + 1 top-level note, archive excluded), got %+v", rep.Oversized)
	}

	// sessionStart stays clean (no cold-start memory-size nag; dream handles slimming).
	startPreamble := sp.sessionStart()
	for _, banned := range []string{"over the ~24 KB budget", "Oversized memory files:", "big-topic-history.md"} {
		if strings.Contains(startPreamble, banned) {
			t.Fatalf("sessionStart must not inject cold-start memory-size nag %q:\n%s", banned, startPreamble)
		}
	}

	// finishHandover surfaces violation summary on the handover event.
	hAt := time.Date(2026, 12, 4, 10, 0, 0, 0, time.Local)
	sp.mu.Lock()
	sp.handover = &handover{at: hAt, kind: "claude", session: "sess-h1", pct: 65}
	sp.mu.Unlock()
	sp.finishHandover(context.Background(), &handover{at: hAt, kind: "claude", session: "sess-h1", pct: 65})
	history.Lock()
	keptHist := history.list[:0]
	for _, h := range history.list {
		if h.Session != "sess-h1" {
			keptHist = append(keptHist, h)
		}
	}
	history.list = keptHist
	history.Unlock()
	sp.mu.Lock()
	lastHandoverEvent := sp.st.Entries[len(sp.st.Entries)-1].Text
	sp.mu.Unlock()
	if !strings.Contains(lastHandoverEvent, "前置记忆") || !strings.Contains(lastHandoverEvent, "tasks/todo-error-oversized.md") {
		t.Fatalf("finishHandover event should note budget/oversized violation, got: %q", lastHandoverEvent)
	}

	// finishDream appends exactly one "- Memory volume:" stats line, preserves dreamSummary,
	// and does NOT cause false-positive dreamAttentionLines even when filename has "todo"/"error".
	dAt := time.Date(2026, 12, 4, 4, 0, 0, 0, time.Local)
	dreamsDir := filepath.Join(sp.routerDir(), "dreams")
	if err := os.MkdirAll(dreamsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	journalPath := filepath.Join(dreamsDir, journalName(dAt)+".md")
	if err := os.WriteFile(journalPath, []byte("整理了指令与任务归档。\n\n- 常规巡检正常。\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sp.finishDream(context.Background(), &dreamRun{at: dAt, reason: "nightly"}, true)
	afterJournal, err := os.ReadFile(journalPath)
	if err != nil {
		t.Fatal(err)
	}
	jText := string(afterJournal)
	if !strings.Contains(jText, "- Memory volume: up-front ") || !strings.Contains(jText, "tasks/todo-error-oversized.md") {
		t.Fatalf("dream journal missing auto-appended volume stats:\n%s", jText)
	}
	if gotSum := dreamSummary(journalPath); gotSum != "整理了指令与任务归档。" {
		t.Fatalf("dreamSummary = %q, want original first line", gotSum)
	}
	if hits := dreamAttentionLines(jText); len(hits) != 0 {
		t.Fatalf("volume stats line must not trigger false-positive dreamAttentionLines: %v", hits)
	}
	// Idempotent append check.
	appendDreamVolumeStats(journalPath, rep.dreamStatsLine())
	afterJournal2, _ := os.ReadFile(journalPath)
	if strings.Count(string(afterJournal2), "Memory volume:") != 1 {
		t.Fatalf("appendDreamVolumeStats must be idempotent:\n%s", string(afterJournal2))
	}
}

func TestDeferredApprovalTokensLifecycleChannelsPersistenceAndRace(t *testing.T) {
	t.Parallel()

	disableAuthDelaysForTest(t)
	hubA := newTestAPIHub(t, "HubAlpha")

	// Register a mock GitForge commenter on Hub A.
	var forgePosts atomic.Int32
	forgeStub := &stubForgeCommenter{
		stubForgeProvider: stubForgeProvider{name: "mockforge"},
		onComment: func(_ gitforge.CommentTarget, _ string) (gitforge.CommentResult, error) {
			n := forgePosts.Add(1)
			return gitforge.CommentResult{Provider: "mockforge", Repo: "org/app", Number: 7, CommentID: fmt.Sprintf("c%d", n), URL: "https://example.com/7"}, nil
		},
	}
	forgeAdapter := newForgeIntegration(hubA.sup.integrations, forgeStub)
	hubA.sup.integrations.Register(forgeAdapter)
	enForge := true
	if _, err := hubA.sup.integrations.Save("mockforge", SaveRequest{
		Enabled: &enForge,
		Config:  json.RawMessage(`{"repos":["org/app"],"handle_mode":"advise","configured":true}`),
		Secrets: map[string]string{"pat": "tok-ok"},
	}); err != nil {
		t.Fatalf("Save mockforge: %v", err)
	}

	// 1) Posting an explicit approval draft with --opt + --approval-action mints a PENDING token
	//    (not leaked in HTTP response, not usable yet).
	respDraft, draftRaw := hubA.doOwner("POST", "/api/super/reply", map[string]any{
		"text":             "拟向好友同步上线窗口，是否发送？",
		"options":          []string{"按草稿发回", "改一下再发", "先不回"},
		"approval_action":  approvalActionForgeComment,
		"approval_target":  "mockforge:org/app#7",
		"approval_options": []string{"1"},
	})
	if respDraft.StatusCode != 200 {
		t.Fatalf("POST /api/super/reply = %d: %s", respDraft.StatusCode, draftRaw)
	}
	if strings.Contains(string(draftRaw), approvalTokenPrefix) {
		t.Fatalf("reply response must NOT leak unactivated approval token: %s", draftRaw)
	}
	var draftOut struct {
		Entry           string `json:"entry"`
		ApprovalPending bool   `json:"approval_pending"`
	}
	_ = json.Unmarshal(draftRaw, &draftOut)
	if draftOut.Entry == "" || !draftOut.ApprovalPending {
		t.Fatalf("expected approval_pending=true on --opt reply, got: %s", draftRaw)
	}
	recPending, ok := hubA.sup.approvalStatusForEntry(draftOut.Entry)
	if !ok || recPending.Status != approvalStatusPending || !strings.HasPrefix(recPending.Token, approvalTokenPrefix) {
		t.Fatalf("expected pending approvalToken record, got %+v ok=%v", recPending, ok)
	}

	// 2) Rejects: confirm:true without token, forged token, and unactivated pending token!
	for _, tc := range []struct {
		name     string
		body     map[string]any
		wantCode string
	}{
		{"legacy_bool_only", map[string]any{"body": "hi", "confirm": true}, "approval_required"},
		{"forged_token", map[string]any{"body": "hi", "confirm": "apv_deadbeef00000000"}, "approval_invalid"},
		{"pending_unactivated", map[string]any{"body": "hi", "confirm": true, "approval_token": recPending.Token}, "approval_pending"},
	} {
		rF, bF := hubA.doOwner("POST", "/api/super/integrations/mockforge/comment", map[string]any{
			"thread":         "mockforge:org/app#7",
			"body":           "LGTM",
			"confirm":        tc.body["confirm"],
			"approval_token": tc.body["approval_token"],
		})
		if rF.StatusCode != http.StatusForbidden || !strings.Contains(string(bF), tc.wantCode) {
			t.Fatalf("forge %s: expected 403 with %q, got %d %s", tc.name, tc.wantCode, rF.StatusCode, bF)
		}
	}

	// 3) Free-text quoted reply (without clicking an --opt button) closes the card
	//    and revokes its pending token so it can never later be activated or consumed.
	hubA.doOwner("POST", "/api/super/say", map[string]any{
		"text": "先等五分钟",
		"re":   draftOut.Entry,
	})
	if st, _ := hubA.sup.approvalStatusForEntry(draftOut.Entry); st.Status != approvalStatusRevoked {
		t.Fatalf("free-text quoted reply must revoke pending token, got status=%q", st.Status)
	}
	if r, b := hubA.doOwner("POST", "/api/super/integrations/mockforge/comment", map[string]any{"thread": "mockforge:org/app#7", "body": "hi", "approval_token": recPending.Token}); r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), "approval_revoked") {
		t.Fatalf("expected 403 approval_revoked after quoted reply, got %d %s", r.StatusCode, b)
	}

	// 4) Clicking a decline option ("先不回") revokes the pending token -> 403 approval_revoked!
	_, draftDeclineRaw := hubA.doOwner("POST", "/api/super/reply", map[string]any{
		"text":            "第二份草稿",
		"options":         []string{"确认发送", "先不回"},
		"approval_action": approvalActionForgeComment,
		"approval_target": "mockforge:org/app#7",
	})
	var draftDecline struct{ Entry string }
	_ = json.Unmarshal(draftDeclineRaw, &draftDecline)
	decRec, _ := hubA.sup.approvalStatusForEntry(draftDecline.Entry)
	hubA.doOwner("POST", "/api/super/say", map[string]any{
		"text": "先不回",
		"re":   draftDecline.Entry,
		"pick": true,
	})
	if afterDec, _ := hubA.sup.approvalStatusForEntry(draftDecline.Entry); afterDec.Status != approvalStatusRevoked {
		t.Fatalf("picking decline option should revoke token, got %+v", afterDec)
	}
	if r, b := hubA.doOwner("POST", "/api/super/integrations/mockforge/comment", map[string]any{"thread": "mockforge:org/app#7", "body": "hi", "approval_token": decRec.Token}); r.StatusCode != 403 || !strings.Contains(string(b), "approval_revoked") {
		t.Fatalf("expected 403 approval_revoked, got %d %s", r.StatusCode, b)
	}

	// 5) Dismissing a card revokes its pending token.
	_, draftDismissRaw := hubA.doOwner("POST", "/api/super/reply", map[string]any{
		"text":            "待忽略草稿",
		"options":         []string{"确认发送", "取消"},
		"approval_action": approvalActionForgeComment,
		"approval_target": "mockforge:org/app#7",
	})
	var draftDismiss struct{ Entry string }
	_ = json.Unmarshal(draftDismissRaw, &draftDismiss)
	disRec, _ := hubA.sup.approvalStatusForEntry(draftDismiss.Entry)
	hubA.doOwner("POST", "/api/super/dismiss", map[string]any{"id": draftDismiss.Entry})
	if r, b := hubA.doOwner("POST", "/api/super/integrations/mockforge/comment", map[string]any{"thread": "mockforge:org/app#7", "body": "hi", "approval_token": disRec.Token}); r.StatusCode != 403 || !strings.Contains(string(b), "approval_revoked") {
		t.Fatalf("dismissed card token must be revoked, got %d %s", r.StatusCode, b)
	}

	// 6) Clicking an approving option in Web UI activates the token, attaches it to Trigger.ApprovalToken
	//    (keeping Trigger.Text pure), renders it in formatDeliverPrompt & Show(), survives SQLite reload,
	//    authorizes exactly ONE send, and blocks replay!
	_, draftApproveRaw := hubA.doOwner("POST", "/api/super/reply", map[string]any{
		"text":             "PR #7 评审结论与草稿",
		"options":          []string{"发表评论", "只改本地", "取消"},
		"approval_action":  "forge_comment",
		"approval_target":  "mockforge:org/app#7",
		"approval_options": []string{"1"},
	})
	var draftApprove struct{ Entry string }
	_ = json.Unmarshal(draftApproveRaw, &draftApprove)

	_, pickRaw := hubA.doOwner("POST", "/api/super/say", map[string]any{
		"text": "发表评论",
		"re":   draftApprove.Entry,
		"pick": true,
	})
	var pickResp struct {
		Trigger string `json:"trigger"`
		Picked  bool   `json:"picked"`
	}
	_ = json.Unmarshal(pickRaw, &pickResp)
	if !pickResp.Picked || pickResp.Trigger == "" {
		t.Fatalf("unexpected pick response: %s", pickRaw)
	}

	actRec, ok := hubA.sup.approvalStatusForEntry(draftApprove.Entry)
	if !ok || actRec.Status != approvalStatusActive || actRec.TriggerID != pickResp.Trigger {
		t.Fatalf("expected active approval token bound to trigger %s, got %+v", pickResp.Trigger, actRec)
	}

	// Verify Trigger.Text stays clean while formatDeliverPrompt and Show() surface the token.
	hubA.sup.mu.Lock()
	pickTrig := hubA.sup.findTriggerLocked(pickResp.Trigger)
	hubA.sup.mu.Unlock()
	if pickTrig == nil || pickTrig.ApprovalToken != actRec.Token || strings.Contains(pickTrig.Text, actRec.Token) {
		t.Fatalf("pick trigger should store token in ApprovalToken without mutating Text: %+v", pickTrig)
	}
	delivered := formatDeliverPrompt(routerName, false, "", 200, "calico", []*Trigger{pickTrig})
	if !strings.Contains(delivered, "--confirm="+actRec.Token) {
		t.Fatalf("delivered router prompt missing approval token:\n%s", delivered)
	}
	if shown, ok := hubA.sup.Show(pickResp.Trigger); !ok || !strings.Contains(shown, "approval_token: "+actRec.Token) {
		t.Fatalf("Show(%s) missing approval_token:\n%s", pickResp.Trigger, shown)
	}

	// Simulate in-memory cache reset -> reload from SQLite seamlessly.
	hubA.sup.mu.Lock()
	hubA.sup.approvalTokens = nil
	hubA.sup.approvalLoaded = false
	hubA.sup.mu.Unlock()

	// Scoped token rejects wrong action (feishu_reply) and wrong target (mockforge:org/app#99) without burning token!
	if r, b := hubA.doOwner("POST", "/api/super/approvals/consume", map[string]any{"token": actRec.Token, "action": "feishu_reply", "target": "mockforge:org/app#7"}); r.StatusCode != 403 || !strings.Contains(string(b), "action_mismatch") {
		t.Fatalf("expected action_mismatch on feishu reply, got %d %s", r.StatusCode, b)
	}
	if r, b := hubA.doOwner("POST", "/api/super/integrations/mockforge/comment", map[string]any{"thread": "mockforge:org/app#99", "body": "wrong target", "confirm": actRec.Token}); r.StatusCode != 403 || !strings.Contains(string(b), "approval_target_mismatch") {
		t.Fatalf("expected approval_target_mismatch on #99, got %d %s", r.StatusCode, b)
	}
	// Empty body pre-flight 400 also preserves the token!
	if r, _ := hubA.doOwner("POST", "/api/super/integrations/mockforge/comment", map[string]any{"thread": "mockforge:org/app#7", "body": "   ", "confirm": actRec.Token}); r.StatusCode != 400 {
		t.Fatalf("expected 400 on empty body")
	}

	// Concurrent race: 16 goroutines try to consume the same active token simultaneously -> exactly 1 succeeds!
	var wg sync.WaitGroup
	var okCnt, usedCnt atomic.Int32
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, b := hubA.doOwner("POST", "/api/super/integrations/mockforge/comment", map[string]any{
				"thread":  "mockforge:org/app#7",
				"body":    "LGTM after verification",
				"confirm": actRec.Token,
			})
			switch {
			case r.StatusCode == 200:
				okCnt.Add(1)
			case (r.StatusCode == 403 && strings.Contains(string(b), "approval_used")) ||
				(r.StatusCode == 409 && strings.Contains(string(b), "approval_in_flight")):
				usedCnt.Add(1)
			default:
				t.Errorf("unexpected race status=%d body=%s", r.StatusCode, b)
			}
		}()
	}
	wg.Wait()
	if okCnt.Load() != 1 || usedCnt.Load() != 15 || forgePosts.Load() != 1 {
		t.Fatalf("concurrent token spend: ok=%d used=%d posts=%d, want 1/15/1", okCnt.Load(), usedCnt.Load(), forgePosts.Load())
	}

	// 7) External channel pick (EmitHuman Pick=true) + expired token check.
	sink := &managerSink{mgr: hubA.sup.integrations, kind: feishuKind}
	extScope, err := normalizeApprovalScope(approvalActionForgeComment, "mockforge:org/app#7", "", nil, []string{"立即发信", "取消"})
	if err != nil {
		t.Fatalf("normalizeApprovalScope: %v", err)
	}
	eExt, _, _, _, err := hubA.sup.postReplyWithRemind(mainThread, "外部卡片确认发信", "", "", []string{"立即发信", "取消"}, false, nil, SourceMeta{}, false, false, "", nil, "", "", nil, extScope)
	if err != nil {
		t.Fatalf("postReplyWithRemind: %v", err)
	}
	if err := sink.EmitHuman(context.Background(), HumanEvent{
		Source:    feishuKind,
		Thread:    mainThread,
		From:      "feishu",
		Text:      "立即发信",
		ReEntryID: eExt.ID,
		Pick:      true,
	}); err != nil {
		t.Fatalf("EmitHuman pick: %v", err)
	}
	extTokRec, _ := hubA.sup.approvalStatusForEntry(eExt.ID)
	if extTokRec.Status != approvalStatusActive {
		t.Fatalf("EmitHuman pick must activate token, got %+v", extTokRec)
	}
	// Advance clock past 2h active TTL -> expired -> 403 approval_expired!
	hubA.sup.mu.Lock()
	hubA.sup.nowFn = func() time.Time { return time.Now().Add(3 * time.Hour) }
	hubA.sup.mu.Unlock()
	if r, b := hubA.doOwner("POST", "/api/super/integrations/mockforge/comment", map[string]any{"thread": "mockforge:org/app#7", "body": "late", "approval_token": extTokRec.Token}); r.StatusCode != 403 || !strings.Contains(string(b), "approval_expired") {
		t.Fatalf("expected 403 approval_expired, got %d %s", r.StatusCode, b)
	}
	hubA.sup.mu.Lock()
	hubA.sup.nowFn = nil
	hubA.sup.mu.Unlock()

	// 8) Picking an approval option activates the token & authorizes real forge comment!
	_, revDraftRaw := hubA.doOwner("POST", "/api/super/reply", map[string]any{
		"text":            "同步上线窗口到 MR",
		"options":         []string{"按推荐发知会", "跳过"},
		"approval_action": approvalActionForgeComment,
		"approval_target": "mockforge:org/app#7",
	})
	var revDraft struct{ Entry string }
	_ = json.Unmarshal(revDraftRaw, &revDraft)
	rPick, bPick := hubA.doOwner("POST", "/api/super/say", map[string]any{
		"re": revDraft.Entry, "pick": true, "text": "按推荐发知会",
	})
	if rPick.StatusCode != 200 {
		t.Fatalf("pick approval option failed: %d %s", rPick.StatusCode, bPick)
	}
	revTokRec, _ := hubA.sup.approvalStatusForEntry(revDraft.Entry)
	if revTokRec.Status != approvalStatusActive {
		t.Fatalf("pick must activate approval token, got %+v", revTokRec)
	}
	rForgeOK, bForgeOK := hubA.doOwner("POST", "/api/super/integrations/mockforge/comment", map[string]any{"thread": "mockforge:org/app#7",
		"body":    "今晚 22:00 完成灰度。",
		"confirm": revTokRec.Token,
	})
	if rForgeOK.StatusCode != 200 {
		t.Fatalf("confirmed forge comment with activated token failed: %d %s", rForgeOK.StatusCode, bForgeOK)
	}
	// Replay of consumed forge token must fail with approval_used.
	if rReplay, bReplay := hubA.doOwner("POST", "/api/super/integrations/mockforge/comment", map[string]any{"thread": "mockforge:org/app#7",
		"body":    "replay",
		"confirm": revTokRec.Token,
	}); rReplay.StatusCode != 403 || !strings.Contains(string(bReplay), "approval_used") {
		t.Fatalf("replay of forge token must fail 403 approval_used, got %d %s", rReplay.StatusCode, bReplay)
	}

	// 9) CLI flag parsers support --confirm=<token>, --approval-token <token>, and --approve-opt.
	fBody, err := parseFeishuReply([]string{"已修复", "--chat", "oc_1", "--reply-to", "om_1", "--confirm=apv_tok1"}, nil, true)
	if err != nil || fBody["approval_token"] != "apv_tok1" || fBody["confirm"] != true || fBody["text"] != "已修复" {
		t.Fatalf("parseFeishuReply --confirm=tok: %+v err=%v", fBody, err)
	}
	prov, gBody, err := parseForgeComment([]string{"--thread", "github:org/repo#3", "--approval-token", "apv_tok2", "-"}, bytes.NewBufferString("ship it"), false)
	if err != nil || prov != "github" || gBody["approval_token"] != "apv_tok2" || gBody["confirm"] != true || gBody["body"] != "ship it" {
		t.Fatalf("parseForgeComment --approval-token: prov=%q body=%+v err=%v", prov, gBody, err)
	}
	rBody, err := parseReply([]string{"Send?", "--opt", "Send", "--opt", "Cancel", "--approval-action", "feishu_reply", "--approval-target", "sam", "--approve-opt", "1"}, nil, true)
	if err != nil || rBody["approval_action"] != "feishu_reply" || rBody["approval_target"] != "sam" {
		t.Fatalf("parseReply approval flags: %+v err=%v", rBody, err)
	}

	_ = httptest.NewRecorder()
}

type stubForgeCommenter struct {
	stubForgeProvider
	onComment func(target gitforge.CommentTarget, body string) (gitforge.CommentResult, error)
}

func (s *stubForgeCommenter) PostComment(_ context.Context, _ gitforge.Config, target gitforge.CommentTarget, body string) (gitforge.CommentResult, error) {
	if s.onComment != nil {
		return s.onComment(target, body)
	}
	return gitforge.CommentResult{Provider: s.name, Repo: target.Repo, Number: target.Number, CommentID: "c1"}, nil
}
